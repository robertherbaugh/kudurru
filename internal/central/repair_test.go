package central_test

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/robertherbaugh/kudurru/internal/central"
)

// columnsOf returns the NOT NULL columns of table without a default.
func columnsOf(t *testing.T, q interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}, table string) []string {
	t.Helper()
	rows, err := q.Query(t.Context(), `SELECT column_name FROM information_schema.columns
		WHERE table_schema=current_schema() AND table_name=$1 AND is_nullable='NO' AND column_default IS NULL`, table)
	if err != nil {
		t.Fatal(err)
	}
	cols, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(cols) == 0 {
		t.Fatalf("columns of %s: %v %v", table, cols, err)
	}
	return cols
}

// TestMigrationRepairsEveryReference stores one id without an entry in each
// column that 0004 gives a foreign key, as 0.1.0 did after a transaction
// failed (D458). The columns come from the migration, so that a list in
// repair.go that lacks one fails here.
func TestMigrationRepairsEveryReference(t *testing.T) {
	_, p := v010Tables(t)
	ctx := t.Context()
	sql, err := os.ReadFile("migrations/0004_dictionary_retention.sql")
	if err != nil {
		t.Fatal(err)
	}
	fks := regexp.MustCompile(`ALTER TABLE (\w+) ADD CONSTRAINT \w+ FOREIGN KEY \((\w+)\) REFERENCES (dict_\w+) \(id\)`).FindAllStringSubmatch(string(sql), -1)
	if want := strings.Count(string(sql), "FOREIGN KEY"); len(fks) != want || want == 0 {
		t.Fatalf("parsed %d of %d foreign keys", len(fks), want)
	}
	if _, err := p.Exec(ctx, `CREATE TABLE query_19700101 PARTITION OF query FOR VALUES FROM (0) TO (86400000000);
		INSERT INTO source(uuid,kind,node) VALUES('s','querylog','n');
		INSERT INTO dict_node(name) VALUES('good'); INSERT INTO dict_client(ip) VALUES('192.0.2.1'); INSERT INTO dict_domain(name) VALUES('good.example');
		INSERT INTO dict_upstream(addr) VALUES('good'); INSERT INTO dict_zone(name) VALUES('good.example'); INSERT INTO dict_list(name) VALUES('good')`); err != nil {
		t.Fatal(err)
	}
	type ref struct {
		table, column, dict string
		id                  int
	}
	var refs []ref
	want := map[string]int{}
	for i, fk := range fks {
		r := ref{fk[1], fk[2], fk[3], 100 + i}
		refs = append(refs, r)
		want[r.dict]++
		cols, vals := []string{r.column}, []string{fmt.Sprint(r.id)}
		for _, c := range columnsOf(t, p, r.table) {
			if c != r.column {
				cols, vals = append(cols, c), append(vals, "1")
			}
		}
		if _, err := p.Exec(ctx, `INSERT INTO `+r.table+` (`+strings.Join(cols, ",")+`) VALUES (`+strings.Join(vals, ",")+`)`); err != nil {
			t.Fatalf("%s.%s: %v", r.table, r.column, err)
		}
	}
	// The name of one placeholder is taken: a client asked for it.
	var taken ref
	for _, r := range refs {
		if r.table == "rollup_domain_1h" && r.column == "domain" {
			taken = r
		}
	}
	if _, err := p.Exec(ctx, `INSERT INTO dict_domain(name) VALUES($1)`, fmt.Sprintf("unknown-%d.invalid", taken.id)); err != nil {
		t.Fatal(err)
	}

	res, err := central.Migrate(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(res.Placeholders) != fmt.Sprint(want) || res.PlaceholderCount() != len(refs) {
		t.Fatalf("placeholders %v, want %v", res.Placeholders, want)
	}
	for _, r := range refs {
		col := "name"
		if r.dict == "dict_upstream" {
			col = "addr"
		}
		var name string
		if err := p.QueryRow(ctx, `SELECT d.`+col+` FROM `+r.table+` x JOIN `+r.dict+` d ON d.id=x.`+r.column+` WHERE x.`+r.column+`=$1`, r.id).Scan(&name); err != nil {
			t.Fatalf("%s.%s: %v", r.table, r.column, err)
		}
		if !strings.HasPrefix(name, fmt.Sprintf("unknown-%d", r.id)) {
			t.Errorf("%s.%s: name %q", r.table, r.column, name)
		}
		if (r.dict == "dict_domain" || r.dict == "dict_zone") && !strings.HasSuffix(name, ".invalid") {
			t.Errorf("%s.%s: name %q is not reserved", r.table, r.column, name)
		}
	}
	// A new entry does not get the id of a placeholder.
	for dict, insert := range map[string]string{
		"dict_node": `(name) VALUES('new')`, "dict_domain": `(name) VALUES('new.example')`, "dict_client": `(ip) VALUES('192.0.2.2')`,
		"dict_upstream": `(addr) VALUES('new')`, "dict_zone": `(name) VALUES('new')`, "dict_list": `(name) VALUES('new')`, "dict_policy": `(name) VALUES('new')`,
	} {
		var id, highest int64
		if err := p.QueryRow(ctx, `SELECT max(id) FROM `+dict).Scan(&highest); err != nil {
			t.Fatal(err)
		}
		if err := p.QueryRow(ctx, `INSERT INTO `+dict+insert+` RETURNING id`).Scan(&id); err != nil || id <= highest {
			t.Errorf("%s: new id %d after %d: %v", dict, id, highest, err)
		}
	}
	if res, err := central.Migrate(ctx, p); err != nil || res.PlaceholderCount() != 0 {
		t.Fatalf("second run: %+v %v", res, err)
	}
}

// TestMigrationRepairWaitsForOldWriters: a 0.1 node that is still connected
// commits a missing id after the migration started. The migration waits for
// it and repairs that id too.
func TestMigrationRepairWaitsForOldWriters(t *testing.T) {
	_, p := v010Tables(t)
	ctx := t.Context()
	old, err := p.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = old.Rollback(context.Background()) }()
	// The order of a 0.1 shipping transaction: source first, then its rows.
	if _, err := old.Exec(ctx, `INSERT INTO source(uuid,kind,node) VALUES('old','querylog','old')`); err != nil {
		t.Fatal(err)
	}
	type result struct {
		res central.MigrateResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := central.Migrate(ctx, p)
		done <- result{res, err}
	}()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var waiting bool
		if err := p.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks WHERE NOT granted AND relation='source'::regclass)`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the migration did not wait for the open writer")
		}
	}
	if _, err := old.Exec(ctx, `INSERT INTO rollup_domain_1d(ts,node,domain,total) VALUES(0,7,8,9)`); err != nil {
		t.Fatal(err)
	}
	if err := old.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.err != nil || r.res.Placeholders["dict_node"] != 1 || r.res.Placeholders["dict_domain"] != 1 {
		t.Fatalf("%+v %v", r.res, r.err)
	}
	var node, domain string
	var total int64
	if err := p.QueryRow(ctx, `SELECT n.name,d.name,r.total FROM rollup_domain_1d r JOIN dict_node n ON n.id=r.node JOIN dict_domain d ON d.id=r.domain`).Scan(&node, &domain, &total); err != nil ||
		node != "unknown-7" || domain != "unknown-8.invalid" || total != 9 {
		t.Fatalf("%q %q %d %v", node, domain, total, err)
	}
}
