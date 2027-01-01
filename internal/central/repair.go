package central

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// dictionaryRepairVersion is the migration whose foreign keys need every
// dictionary reference to exist (0004_dictionary_retention.sql).
const dictionaryRepairVersion = 4

// legacyDictionary is one dictionary of schema 3 with every column that
// refers to it. The list is frozen with migration 0004: a test compares it
// with the foreign keys of that file.
type legacyDictionary struct {
	table string
	// insert adds the placeholders of the ids $1; every name holds the id.
	insert string
	refs   []legacyReference
}

type legacyReference struct{ table, column string }

// placeholderInsert is the insert of a dictionary whose unique column col
// gets 'unknown-<id><suffix>'. A name that a client really used gets a
// random tail, so that no name can stop the migration.
func placeholderInsert(table, col, suffix string) string {
	return `INSERT INTO ` + table + ` (id, ` + col + `) OVERRIDING SYSTEM VALUE
		SELECT i, CASE WHEN EXISTS (SELECT 1 FROM ` + table + ` WHERE ` + col + ` = 'unknown-' || i || '` + suffix + `')
			THEN 'unknown-' || i || '-' || gen_random_uuid() || '` + suffix + `' ELSE 'unknown-' || i || '` + suffix + `' END
		FROM unnest($1::bigint[]) AS t(i)`
}

func legacyDictionaries() []legacyDictionary {
	all := []string{"query",
		"rollup_1m", "rollup_client_1m", "rollup_qtype_1m", "rollup_upstream_1m",
		"rollup_1h", "rollup_client_1h", "rollup_qtype_1h", "rollup_upstream_1h", "rollup_domain_1h", "rollup_list_1h", "rollup_zone_1h",
		"rollup_1d", "rollup_client_1d", "rollup_domain_1d"}
	node := legacyDictionary{table: "dict_node", insert: placeholderInsert("dict_node", "name", "")}
	for _, t := range all {
		node.refs = append(node.refs, legacyReference{t, "node"})
	}
	return []legacyDictionary{
		node,
		// An empty address is what a privacy mode stores: readers show the name.
		{"dict_client", `INSERT INTO dict_client (id, ip, name) OVERRIDING SYSTEM VALUE
			SELECT i, '', CASE WHEN EXISTS (SELECT 1 FROM dict_client WHERE ip = '' AND name = 'unknown-' || i)
				THEN 'unknown-' || i || '-' || gen_random_uuid() ELSE 'unknown-' || i END
			FROM unnest($1::bigint[]) AS t(i)`,
			[]legacyReference{{"query", "client"}, {"rollup_client_1m", "client"}, {"rollup_client_1h", "client"}, {"rollup_client_1d", "client"}}},
		{"dict_domain", placeholderInsert("dict_domain", "name", ".invalid"),
			[]legacyReference{{"query", "domain"}, {"query", "cname"}, {"rollup_domain_1h", "domain"}, {"rollup_domain_1d", "domain"}}},
		{"dict_upstream", placeholderInsert("dict_upstream", "addr", ""),
			[]legacyReference{{"query", "upstream"}, {"rollup_upstream_1m", "upstream"}, {"rollup_upstream_1h", "upstream"}}},
		{"dict_zone", placeholderInsert("dict_zone", "name", ".invalid"),
			[]legacyReference{{"query", "zone"}, {"rollup_zone_1h", "zone"}}},
		{"dict_list", placeholderInsert("dict_list", "name", ""),
			[]legacyReference{{"query", "list"}, {"rollup_list_1h", "list"}}},
		{"dict_policy", placeholderInsert("dict_policy", "name", ""),
			[]legacyReference{{"query", "policy"}}},
	}
}

// repairDictionaries adds a placeholder for every dictionary id that a
// retained row names and the dictionary does not have, and returns how many
// it added per dictionary.
//
// 0.1.0 cached the id of a new entry before the transaction that inserted
// it committed. When that transaction failed, the entry was rolled back,
// and the node stored later rows with the cached id (D458). The numbers of
// these rows are correct and only their name is lost, so they stay.
func repairDictionaries(ctx context.Context, tx pgx.Tx) (map[string]int, error) {
	// Every shipping transaction writes source first. The lock waits for the
	// open ones and holds off a 0.1 node that is still connected, which could
	// otherwise store another such id before the foreign keys exist.
	if _, err := tx.Exec(ctx, `LOCK TABLE source IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return nil, err
	}
	added := map[string]int{}
	for _, d := range legacyDictionaries() {
		refs := make([]string, len(d.refs))
		for i, r := range d.refs {
			refs[i] = `SELECT ` + r.column + `::bigint AS id FROM ` + r.table
		}
		//nolint:gosec // table and column names are constants of this file
		rows, err := tx.Query(ctx, `SELECT DISTINCT r.id FROM (`+strings.Join(refs, " UNION ALL ")+`) r
			LEFT JOIN `+d.table+` d ON d.id = r.id WHERE r.id IS NOT NULL AND d.id IS NULL`)
		if err != nil {
			return nil, fmt.Errorf("find missing entries of %s: %w", d.table, err)
		}
		missing, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return nil, fmt.Errorf("find missing entries of %s: %w", d.table, err)
		}
		if len(missing) == 0 {
			continue
		}
		if _, err := tx.Exec(ctx, d.insert, missing); err != nil {
			return nil, fmt.Errorf("add placeholders to %s: %w", d.table, err)
		}
		// After a restore of an older backup the ids can be ahead of the
		// sequence, which must not give them out again.
		if _, err := tx.Exec(ctx, `SELECT setval(seq, $2::bigint) FROM (SELECT pg_get_serial_sequence($1, 'id')::regclass AS seq) s
			WHERE $2::bigint > coalesce(pg_sequence_last_value(seq), 0)`, d.table, slices.Max(missing)); err != nil {
			return nil, fmt.Errorf("advance the ids of %s: %w", d.table, err)
		}
		added[d.table] = len(missing)
	}
	return added, nil
}
