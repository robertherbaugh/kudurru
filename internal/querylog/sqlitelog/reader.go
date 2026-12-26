package sqlitelog

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Reader answers the §10 stats and log queries for one node. Reads use a
// separate query_only connection pool and never block ingest; results
// include the writer's not-yet-flushed accumulators, so they are current
// to the last committed batch. All methods are safe for concurrent use.
//
// A central reader (NewCentralReader) answers the same questions for every
// node from the central database, whose tables mirror querylog.db.
type Reader struct {
	w *Writer  // a node's querylog.db; nil for a central reader
	c *central // the central database; nil for a node's reader
	d dialect
}

// Read limits.
const (
	DefaultTopN   = 10
	MaxTopN       = 100
	DefaultLimit  = 100
	MaxLimit      = 1000
	maxPoints     = 300
	maxSuggestion = 100
)

// snapshot is a consistent copy of the writer state a read needs.
type snapshot struct {
	scope    Scope // exact central metadata captured in this read snapshot
	now      time.Time
	hourDone int64 // the _1h rollups are readable for hours < hourDone
	dayDone  int64 // the _1d rollups are readable for days < dayDone
	// pendingFrom is the writer's hourDone: hours from here on are in
	// hours. It differs from hourDone while a derived hour is dirty.
	pendingFrom int64
	minutes     map[int64]*minuteAcc
	hours       map[int64]*hourAcc
}

// read pins a WAL snapshot while holding the writer lock, alongside copying
// the pending accumulators. Acquiring the reader connection first keeps pool
// waits outside the writer lock. Later writes/flushes cannot mix newer SQL
// facts or domain-index entries with an older pending-accumulator snapshot.
func (r *Reader) read(ctx context.Context, withHours bool, fn func(tx *rtx, s *snapshot) error) error {
	if r.c != nil {
		return r.c.read(ctx, fn)
	}
	w := r.w
	w.readers.Add(1)
	defer w.readers.Add(-1)
	tx, err := w.r.BeginTx(ctx, nil)
	if err != nil {
		w.mu.Lock()
		closed := w.closed
		w.mu.Unlock()
		if closed {
			return ErrClosed
		}
		return fmt.Errorf("sqlitelog: begin read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return ErrClosed
	}
	// BeginTx is deferred in SQLite: a real table read establishes its WAL
	// end mark. SELECT 1 alone would not pin the database snapshot.
	var version string
	if err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key=?`, metaSchemaVersion).Scan(&version); err != nil {
		w.mu.Unlock()
		return fmt.Errorf("sqlitelog: pin read snapshot: %w", err)
	}
	hourDone, dayDone := w.readableProgress()
	s := &snapshot{now: w.clock.Now(), hourDone: hourDone, dayDone: dayDone, pendingFrom: w.hourDone, minutes: make(map[int64]*minuteAcc, len(w.acc.minutes))}
	for ts, m := range w.acc.minutes {
		c := newMinuteAcc()
		c.merge(m)
		s.minutes[ts] = c
	}
	if withHours {
		s.hours = make(map[int64]*hourAcc, len(w.acc.hours))
		for ts, h := range w.acc.hours {
			c := newHourAcc()
			c.merge(h)
			s.hours[ts] = c
		}
	}
	w.mu.Unlock()
	return fn(&rtx{tx: tx, d: r.d}, s)
}

// readScoped returns metadata from the same snapshot as the answer. Sharing a
// central reader between concurrent requests never shares mutable result state.
func (r *Reader) readScoped(ctx context.Context, withHours bool, start time.Time, fn func(*rtx, *snapshot) error) (Scope, error) {
	var scope Scope
	err := r.read(ctx, withHours, func(tx *rtx, s *snapshot) error {
		scope = s.scope
		if r.c == nil {
			scope = Scope{Scope: ScopeNode, Nodes: []NodeResult{{Name: r.w.opts.Node, OK: true}}}
		}
		return fn(tx, s)
	})
	for i := range scope.Nodes {
		scope.Nodes[i].TookMS = float64(time.Since(start).Microseconds()) / 1000
	}
	return scope, err
}

// window applies the defaults: the last 24 hours ending now.
func (r *Reader) window(w Window) Window {
	if w.Until.IsZero() {
		w.Until = r.now()
	}
	if w.From.IsZero() {
		w.From = w.Until.Add(-24 * time.Hour)
	}
	return w
}

// tier is one resolution of a dimension.
type tier struct {
	table string
	res   int64 // bucket width in seconds; 1 for the fact table
	done  int64 // complete for buckets starting before done
	keep  time.Duration
	facts bool
}

type segment struct {
	t           tier
	from, until int64 // unix s
}

const forever = math.MaxInt64

// cover splits [from, until) across tiers, coarse to fine: each tier takes
// the aligned middle it has complete data for and hands the ragged edges to
// the next finer tier.
func cover(from, until int64, tiers []tier) []segment {
	if from >= until {
		return nil
	}
	if len(tiers) < 1 {
		return nil
	}
	t, finer := tiers[0], tiers[1:]
	if len(finer) == 0 {
		return []segment{{t, from, until}}
	}
	a := ceilTo(from, t.res)
	b := min(floorTo(until, t.res), floorTo(t.done, t.res))
	if a >= b {
		return cover(from, until, finer)
	}
	out := cover(from, a, finer)
	out = append(out, segment{t, a, b})
	return append(out, cover(b, until, finer)...)
}

func ceilTo(v, step int64) int64 {
	f := floorTo(v, step)
	if f == v {
		return v
	}
	return f + step
}

// approximate reports whether a segment reaches past its table's retention.
func approximate(segs []segment, now time.Time) bool {
	for _, s := range segs {
		if s.t.keep > 0 && s.from < now.Add(-s.t.keep).Unix() {
			return true
		}
	}
	return false
}

func bucketExpr(step int64, facts bool) string {
	if step <= 0 {
		return "0"
	}
	if facts {
		return fmt.Sprintf("(ts/1000000/%d)*%d", step, step)
	}
	return fmt.Sprintf("(ts/%d)*%d", step, step)
}

func bucketOf(ts, step int64) int64 {
	if step <= 0 {
		return 0
	}
	return floorTo(ts, step)
}

func (r *Reader) baseTiers(s *snapshot, step int64) []tier {
	all := []tier{
		{table: "rollup_1d", res: 86400, done: s.dayDone},
		{table: "rollup_1h", res: 3600, done: s.hourDone, keep: HourRetention},
		{table: "rollup_1m", res: 60, done: forever, keep: MinuteRetention},
	}
	return stepTiers(all, step)
}

// stepTiers keeps the tiers whose resolution divides step (the finest tier
// always stays).
func stepTiers(all []tier, step int64) []tier {
	if step <= 0 {
		return all
	}
	var out []tier
	for i, t := range all {
		if step%t.res == 0 || i == len(all)-1 {
			out = append(out, t)
		}
	}
	return out
}

// baseSeries sums the rollup_1m-shaped columns per bucket over the window.
func (r *Reader) baseSeries(ctx context.Context, tx *rtx, s *snapshot, from, until, step int64) (map[int64]*[nBase]int64, bool, error) {
	from = floorTo(from, 60)
	segs := cover(from, until, r.baseTiers(s, step))
	out := map[int64]*[nBase]int64{}
	get := func(b int64) *[nBase]int64 {
		v := out[b]
		if v == nil {
			v = new([nBase]int64)
			out[b] = v
		}
		return v
	}
	if len(segs) > 0 {
		var parts []string
		var args []any
		for _, sg := range segs {
			args = append(args, sg.from, sg.until)
			parts = append(parts, `SELECT `+bucketExpr(step, false)+` AS bk, `+strings.Join(baseCols, ",")+` FROM `+sg.t.table+` WHERE ts>=? AND ts<?`+tx.nodeWhere("", &args))
		}
		q := `SELECT bk, ` + sumCols(baseCols) + ` FROM (` + strings.Join(parts, " UNION ALL ") + `) AS u GROUP BY bk` //nolint:gosec // identifiers and expressions are package constants; values are bound parameters
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, false, fmt.Errorf("sqlitelog: base series: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var bk int64
			vals := make([]sql.NullInt64, nBase)
			dest := []any{&bk}
			for i := range vals {
				dest = append(dest, &vals[i])
			}
			if err := rows.Scan(dest...); err != nil {
				return nil, false, err
			}
			v := get(bk)
			for i := range vals {
				v[i] += vals[i].Int64
			}
		}
		if err := rows.Err(); err != nil {
			return nil, false, err
		}
	}
	for ts, m := range s.minutes {
		if ts >= from && ts < until {
			v := get(bucketOf(ts, step))
			for i := range v {
				v[i] += m.base[i]
			}
		}
	}
	return out, approximate(segs, s.now), nil
}

// keyedSource describes one keyed dimension at every resolution.
type keyedSource struct {
	tiers []tier
	// rollup expressions
	key, a, b string
	// fact-table expressions and filter
	fKey, fA, fB, fWhere string
	// pending contributions
	minute func(m *minuteAcc, emit func(k, a, b int64))
	hour   func(h *hourAcc, emit func(k, a, b int64))
	// domainFacts uses the exact retained-fact domain/hour index.
	domainFacts bool
	// byDevice adds up the client rows of one enrolled device (deviceKeys)
	// before anything is filtered, ordered or cut off.
	byDevice bool
}

type keyedRow struct{ bk, k, a, b int64 }

// keyed aggregates a dimension over the window: one SQL statement over the
// tier segments plus the pending accumulators (passed as JSON), grouped by
// (bucket, key), filtered by having, ordered and limited in SQLite.
func (r *Reader) keyed(ctx context.Context, tx *rtx, s *snapshot, src keyedSource, from, until, step int64, having, order string, limit int, countOnly bool) ([]keyedRow, int64, bool, error) {
	if src.minute != nil {
		from = floorTo(from, 60)
	}
	segs := cover(from, until, stepTiers(src.tiers, step))
	var parts []string
	var args []any
	pending := pendingJSON{}
	nowS := s.now.Unix()
	for _, sg := range segs {
		if sg.t.facts {
			if src.domainFacts && (step <= 0 || step%3600 == 0) {
				parts = append(parts, domainFactParts(tx, sg, step, &args)...)
				continue
			}
			if src.hour != nil && s.hours != nil && sg.from >= s.pendingFrom && sg.from%3600 == 0 && sg.until >= nowS {
				for h, acc := range s.hours {
					if h >= sg.from && h < sg.until {
						src.hour(acc, func(k, a, b int64) { pending.add(bucketOf(h, step), k, a, b) })
					}
				}
				continue
			}
			where := ""
			if src.fWhere != "" {
				where = " AND " + src.fWhere
			}
			args = append(args, sg.from*1e6, sg.until*1e6)
			parts = append(parts, `SELECT `+bucketExpr(step, true)+` AS bk, `+src.fKey+` AS k, `+src.fA+` AS a, `+src.fB+` AS b FROM query WHERE ts>=? AND ts<?`+where+tx.nodeWhere("", &args))
			continue
		}
		args = append(args, sg.from, sg.until)
		parts = append(parts, `SELECT `+bucketExpr(step, false)+` AS bk, `+src.key+` AS k, `+src.a+` AS a, `+src.b+` AS b FROM `+sg.t.table+` WHERE ts>=? AND ts<?`+tx.nodeWhere("", &args))
	}
	if src.minute != nil {
		for ts, m := range s.minutes {
			if ts >= from && ts < until {
				src.minute(m, func(k, a, b int64) { pending.add(bucketOf(ts, step), k, a, b) })
			}
		}
	}
	if pending.n > 0 {
		parts = append(parts, `SELECT value->>0, value->>1, value->>2, value->>3 FROM json_each(?)`)
		args = append(args, pending.String())
	}
	if len(parts) == 0 {
		return nil, 0, approximate(segs, s.now), nil
	}
	key, join := "k", ""
	if src.byDevice {
		key, join = "coalesce(dev.dk, u.k)", ` LEFT JOIN `+deviceKeys+` AS dev ON dev.id=u.k`
	}
	q := `SELECT bk, ` + key + ` AS k, sum(a) AS a, sum(b) AS b FROM (` + strings.Join(parts, " UNION ALL ") + `) AS u` + join + ` GROUP BY bk, ` + key //nolint:gosec // identifiers and expressions are package constants; values are bound parameters
	if having != "" {
		q += ` HAVING ` + having
	}
	if countOnly {
		var n int64
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (`+q+`) AS c`, args...).Scan(&n); err != nil {
			return nil, 0, false, fmt.Errorf("sqlitelog: keyed count: %w", err)
		}
		return nil, n, approximate(segs, s.now), nil
	}
	if order != "" {
		q += ` ORDER BY ` + order
	}
	if limit > 0 {
		q += ` LIMIT ` + strconv.Itoa(limit)
	}
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, 0, false, fmt.Errorf("sqlitelog: keyed: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []keyedRow
	for rows.Next() {
		var kr keyedRow
		var k sql.NullInt64
		if err := rows.Scan(&kr.bk, &k, &kr.a, &kr.b); err != nil {
			return nil, 0, false, err
		}
		kr.k = k.Int64
		out = append(out, kr)
	}
	return out, int64(len(out)), approximate(segs, s.now), rows.Err()
}

// pendingJSON builds [[bk,k,a,b],...] for json_each.
type pendingJSON struct {
	b []byte
	n int
}

func (p *pendingJSON) add(bk, k, a, b int64) {
	if p.n == 0 {
		p.b = append(p.b, '[')
	} else {
		p.b = append(p.b, ',')
	}
	p.n++
	p.b = append(p.b, '[')
	p.b = strconv.AppendInt(p.b, bk, 10)
	p.b = append(p.b, ',')
	p.b = strconv.AppendInt(p.b, k, 10)
	p.b = append(p.b, ',')
	p.b = strconv.AppendInt(p.b, a, 10)
	p.b = append(p.b, ',')
	p.b = strconv.AppendInt(p.b, b, 10)
	p.b = append(p.b, ']')
}

func (p *pendingJSON) String() string {
	if p.n == 0 {
		return "[]"
	}
	return string(p.b) + "]"
}

// Dimension sources.

// clientSource counts dictionary rows: an address and name each.
// clientsByDevice is the one that counts clients.
func (r *Reader) clientSource(s *snapshot) keyedSource {
	return keyedSource{
		tiers: []tier{
			{table: "rollup_client_1d", res: 86400, done: s.dayDone},
			{table: "rollup_client_1h", res: 3600, done: s.hourDone, keep: HourRetention},
			{table: "rollup_client_1m", res: 60, done: forever, keep: MinuteRetention},
		},
		key: "client", a: "total", b: "blocked",
		minute: func(m *minuteAcc, emit func(k, a, b int64)) {
			for c, v := range m.clients {
				emit(c, v[0], v[1])
			}
		},
	}
}

// clientsByDevice is clientSource with one key per enrolled device, the
// canonical row id of deviceKeys.
func (r *Reader) clientsByDevice(s *snapshot) keyedSource {
	src := r.clientSource(s)
	src.byDevice = true
	return src
}

func (r *Reader) factTier() tier {
	return tier{table: "query", res: 1, done: forever, keep: r.rawRetention(), facts: true}
}

// now is the reader's clock.
func (r *Reader) now() time.Time {
	if r.c != nil {
		return r.c.opts.Now()
	}
	return r.w.clock.Now()
}

// rawRetention bounds the fact table by age.
func (r *Reader) rawRetention() time.Duration {
	if r.c != nil {
		return r.c.opts.RawRetention
	}
	return r.w.rawRetention()
}

// domainsOnLists is the summary's fourth tile.
func (r *Reader) domainsOnLists() int64 {
	f := r.c.domainsOnLists()
	if r.w != nil {
		f = r.w.opts.DomainsOnLists
	}
	if f == nil {
		return 0
	}
	return f()
}

func (r *Reader) domainSource(s *snapshot) keyedSource {
	return keyedSource{
		tiers: []tier{
			{table: "rollup_domain_1d", res: 86400, done: s.dayDone},
			{table: "rollup_domain_1h", res: 3600, done: s.hourDone, keep: HourRetention},
			r.factTier(),
		},
		key: "domain", a: "total", b: "blocked",
		fKey: "domain", fA: "1", fB: "CASE WHEN status BETWEEN 16 AND 23 THEN 1 ELSE 0 END",
		domainFacts: true,
	}
}

func (r *Reader) listSource(s *snapshot, blocked bool) keyedSource {
	if blocked {
		return keyedSource{
			tiers: []tier{{table: "rollup_list_1h", res: 3600, done: s.hourDone, keep: HourRetention}, r.factTier()},
			key:   "list", a: "hits", b: "hits",
			fKey: "list", fA: "1", fB: "1", fWhere: "list IS NOT NULL AND status BETWEEN 16 AND 23",
			hour: func(h *hourAcc, emit func(k, a, b int64)) {
				for l, v := range h.lists {
					if v[0] > 0 {
						emit(l, v[0], v[0])
					}
				}
			},
		}
	}
	return keyedSource{
		tiers: []tier{r.factTier()},
		fKey:  "list", fA: "1", fB: "0", fWhere: "list IS NOT NULL AND status NOT BETWEEN 16 AND 23",
		hour: func(h *hourAcc, emit func(k, a, b int64)) {
			for l, v := range h.lists {
				if v[1] > 0 {
					emit(l, v[1], 0)
				}
			}
		},
	}
}

func (r *Reader) zoneSource(s *snapshot) keyedSource {
	return keyedSource{
		tiers: []tier{{table: "rollup_zone_1h", res: 3600, done: s.hourDone, keep: HourRetention}, r.factTier()},
		key:   "zone", a: "total", b: "0",
		fKey: "zone", fA: "1", fB: "0", fWhere: "zone IS NOT NULL",
		hour: func(h *hourAcc, emit func(k, a, b int64)) {
			for z, v := range h.zones {
				emit(z, v, 0)
			}
		},
	}
}

func (r *Reader) qtypeSource(s *snapshot) keyedSource {
	return keyedSource{
		tiers: []tier{
			{table: "rollup_qtype_1h", res: 3600, done: s.hourDone, keep: HourRetention},
			{table: "rollup_qtype_1m", res: 60, done: forever, keep: MinuteRetention},
		},
		key: "qtype", a: "total", b: "0",
		minute: func(m *minuteAcc, emit func(k, a, b int64)) {
			for q, v := range m.qtypes {
				emit(int64(q), v, 0)
			}
		},
	}
}
