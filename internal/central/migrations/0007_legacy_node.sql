-- Every cluster-wide read asks which nodes still have rollup cells without a
-- source (0005 keeps those of 0.1). Without an index for that question each
-- read scans the minute tables once for each node that ever existed.
-- The indexes hold only such cells: new rows add nothing, and retention
-- empties them.
CREATE INDEX rollup_1m_legacy_node ON rollup_1m(node) WHERE source IS NULL;
CREATE INDEX rollup_client_1m_legacy_node ON rollup_client_1m(node) WHERE source IS NULL;
CREATE INDEX rollup_qtype_1m_legacy_node ON rollup_qtype_1m(node) WHERE source IS NULL;
CREATE INDEX rollup_upstream_1m_legacy_node ON rollup_upstream_1m(node) WHERE source IS NULL;
CREATE INDEX rollup_1h_legacy_node ON rollup_1h(node) WHERE source IS NULL;
CREATE INDEX rollup_client_1h_legacy_node ON rollup_client_1h(node) WHERE source IS NULL;
CREATE INDEX rollup_qtype_1h_legacy_node ON rollup_qtype_1h(node) WHERE source IS NULL;
CREATE INDEX rollup_upstream_1h_legacy_node ON rollup_upstream_1h(node) WHERE source IS NULL;
CREATE INDEX rollup_domain_1h_legacy_node ON rollup_domain_1h(node) WHERE source IS NULL;
CREATE INDEX rollup_list_1h_legacy_node ON rollup_list_1h(node) WHERE source IS NULL;
CREATE INDEX rollup_zone_1h_legacy_node ON rollup_zone_1h(node) WHERE source IS NULL;
CREATE INDEX rollup_1d_legacy_node ON rollup_1d(node) WHERE source IS NULL;
CREATE INDEX rollup_client_1d_legacy_node ON rollup_client_1d(node) WHERE source IS NULL;
CREATE INDEX rollup_domain_1d_legacy_node ON rollup_domain_1d(node) WHERE source IS NULL;

-- A read of one node asks which sources wrote for it, now or under an earlier
-- name. The indexes on node alone cannot answer that without a visit to each
-- row of the node. They stay: DROP INDEX locks out the reads of connected
-- nodes, and could deadlock with them after a long build.
CREATE INDEX rollup_1m_node_source ON rollup_1m(node, source);
CREATE INDEX rollup_client_1m_node_source ON rollup_client_1m(node, source);
CREATE INDEX rollup_qtype_1m_node_source ON rollup_qtype_1m(node, source);
CREATE INDEX rollup_upstream_1m_node_source ON rollup_upstream_1m(node, source);
CREATE INDEX rollup_1h_node_source ON rollup_1h(node, source);
CREATE INDEX rollup_client_1h_node_source ON rollup_client_1h(node, source);
CREATE INDEX rollup_qtype_1h_node_source ON rollup_qtype_1h(node, source);
CREATE INDEX rollup_upstream_1h_node_source ON rollup_upstream_1h(node, source);
CREATE INDEX rollup_domain_1h_node_source ON rollup_domain_1h(node, source);
CREATE INDEX rollup_list_1h_node_source ON rollup_list_1h(node, source);
CREATE INDEX rollup_zone_1h_node_source ON rollup_zone_1h(node, source);
CREATE INDEX rollup_1d_node_source ON rollup_1d(node, source);
CREATE INDEX rollup_client_1d_node_source ON rollup_client_1d(node, source);
CREATE INDEX rollup_domain_1d_node_source ON rollup_domain_1d(node, source);
CREATE INDEX query_domain_hour_node_source ON query_domain_hour(node, source);
