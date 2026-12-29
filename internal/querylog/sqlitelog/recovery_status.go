package sqlitelog

import (
	"context"
	"strings"
)

// selectSources finds the sources of the selected node once for the whole
// read: those registered for it now, and those with a retained reference to it.
// A renamed source's old node is not reassigned.
func (t *rtx) selectSources(ctx context.Context) error {
	args := []any{t.node}
	where := "s.node=(SELECT name FROM dict_node WHERE id=?) OR " + t.sourceRefWhere("s.id", &args)
	rows, err := t.QueryContext(ctx, "SELECT s.id FROM source s WHERE "+where, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	t.sources = []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		t.sources = append(t.sources, id)
	}
	return rows.Err()
}

// sourceRefWhere is "a retained row of the selected node names this source".
// Like legacyNodeWhere, each table answers with one probe of an index, here on
// (node, source) from migration 0007: the lowest source of the node at or above
// id is id itself. The cost does not grow with the history of the node.
func (t *rtx) sourceRefWhere(id string, args *[]any) string {
	var parts []string
	for _, table := range append([]string{"query_domain_hour"}, rollupTableNames()...) {
		parts = append(parts, id+"=(SELECT min(ref.source) FROM "+table+" ref WHERE ref.source>="+id+t.nodeWhere("ref.", args)+")")
	}
	return strings.Join(parts, " OR ")
}

// sourceWhere limits source rows to those of the selected node (selectSources).
func (t *rtx) sourceWhere(alias string, args *[]any) string {
	if !t.scoped {
		return ""
	}
	*args = append(*args, t.d.idsArg(t.sources))
	return " AND " + t.d.inIDs(alias+"id")
}

func (t *rtx) backfillStatus(ctx context.Context) (*RollupBackfillStatus, error) {
	out := &RollupBackfillStatus{Details: []RollupBackfillDetail{}}
	for _, table := range RollupTables {
		args := []any{}
		q := `SELECT count(*) FROM (SELECT 1 FROM ` + table.Name + ` WHERE source IS NULL` + t.nodeWhere("", &args) + ` LIMIT ?) legacy`
		args = append(args, centralCap+1)
		var n int64
		if err := t.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
			return nil, err
		}
		out.LegacyCells += n
		out.Capped = out.Capped || n > centralCap
	}
	args := []any{}
	where := t.sourceWhere("s.", &args)
	args = append(args, centralCap+1)
	if err := t.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT 1 FROM rollup_input_hour f JOIN source s ON s.id=f.source LEFT JOIN rollup_bucket b ON b.source=f.source AND b.resolution=3600 AND b.ts=f.ts
 WHERE (b.source IS NULL OR b.origin='pending' OR b.origin='synthetic' AND b.revision<>f.revision)`+where+` LIMIT ?) pending`, args...).Scan(&out.PendingHours); err != nil {
		return nil, err
	}
	out.Capped = out.Capped || out.PendingHours > centralCap

	args = []any{}
	where = t.sourceWhere("s.", &args)
	args = append(args, centralCap+1)
	if err := t.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT DISTINCT f.source,(f.ts/86400)*86400 FROM rollup_input_hour f JOIN source s ON s.id=f.source LEFT JOIN rollup_bucket d ON d.source=f.source AND d.resolution=86400 AND d.ts=(f.ts/86400)*86400 WHERE (d.source IS NULL OR d.origin='pending' OR d.origin='synthetic' AND d.revision<>(SELECT sum(i.revision) FROM rollup_input_hour i WHERE i.source=f.source AND i.ts>=(f.ts/86400)*86400 AND i.ts<(f.ts/86400+1)*86400))`+where+` LIMIT ?) pending`, args...).Scan(&out.PendingDays); err != nil {
		return nil, err
	}
	out.Capped = out.Capped || out.PendingDays > centralCap
	args = []any{}
	where = t.sourceWhere("s.", &args)
	args = append(args, 26)
	rows, err := t.QueryContext(ctx, `SELECT s.uuid,r.legacy_before FROM source s JOIN rollup_source_state r ON r.source=s.id WHERE r.legacy_before>0`+where+` ORDER BY s.id LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var d RollupBackfillDetail
		if err := rows.Scan(&d.Source, &d.LegacyBefore); err != nil {
			_ = rows.Close()
			return nil, err
		}
		d.State = ErrRollupLegacy.Error()
		out.Details = append(out.Details, d)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	args = []any{}
	where = t.sourceWhere("s.", &args)
	args = append(args, 26)
	rows, err = t.QueryContext(ctx, `SELECT s.uuid,b.ts,b.resolution,b.error_key FROM source s JOIN (SELECT source,ts,resolution,error_key FROM rollup_bucket WHERE error_key<>'' UNION ALL SELECT f.source,f.ts,3600 AS resolution,'pending_source_rollup' AS error_key FROM rollup_input_hour f WHERE NOT EXISTS(SELECT 1 FROM rollup_bucket h WHERE h.source=f.source AND h.ts=f.ts AND h.resolution=3600)) b ON b.source=s.id WHERE true`+where+` ORDER BY s.id,b.ts LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var d RollupBackfillDetail
		if err := rows.Scan(&d.Source, &d.Hour, &d.Resolution, &d.State); err != nil {
			return nil, err
		}
		out.Details = append(out.Details, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out.Details) > 25 {
		out.Truncated = true
		out.Details = out.Details[:25]
	}
	return out, nil
}

func rollupTableNames() []string {
	out := make([]string, 0, len(RollupTables))
	for _, t := range RollupTables {
		out = append(out, t.Name)
	}
	return out
}
