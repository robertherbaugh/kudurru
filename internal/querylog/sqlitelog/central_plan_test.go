package sqlitelog

import (
	"strings"
	"testing"

	"github.com/robertherbaugh/kudurru/internal/central/centraltest"
)

// Every cluster-wide read asks which nodes still have cells without a source.
// In a database of 0.1 with many former nodes, EXISTS made PostgreSQL scan the
// minute tables once for each node, longer than statement_timeout.
func TestLegacyNodesReadIndexesOnly(t *testing.T) {
	db := centraltest.New(t)
	p, err := db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	// Nodes 1 and 2 have only such cells, node 3 only cells with a source, and
	// the other nodes have none.
	for _, q := range []string{
		`INSERT INTO dict_node(name) SELECT 'n'||g FROM generate_series(1,60) g`,
		`INSERT INTO dict_client(ip) SELECT 'c'||g FROM generate_series(1,10) g`,
		`INSERT INTO source(uuid,kind,node) VALUES('s3','querylog','n3')`,
		`INSERT INTO rollup_client_1m(ts,node,client,total,blocked,source)
		 SELECT ts*60,n,c,1,0,CASE WHEN n=3 THEN (SELECT id FROM source) END
		 FROM generate_series(1,1000) ts, generate_series(1,3) n, generate_series(1,10) c`,
		`ANALYZE`,
	} {
		if _, err := p.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	q := `SELECT n.name FROM dict_node n WHERE ` + legacyNodeWhere("n.id") + ` ORDER BY 1`
	read := func(q string) []string {
		t.Helper()
		rows, err := p.Query(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := strings.Join(read(q), ","); got != "n1,n2" {
		t.Fatalf("legacy nodes %q, want n1,n2", got)
	}
	plan := strings.Join(read("EXPLAIN "+q), "\n")
	if strings.Contains(plan, "Seq Scan on rollup_client_1m") || !strings.Contains(plan, "rollup_client_1m_legacy_node") {
		t.Fatalf("the read scans a rollup table:\n%s", plan)
	}
}
