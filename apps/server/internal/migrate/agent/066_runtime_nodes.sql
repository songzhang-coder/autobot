SET search_path TO agent;

-- v2-node 节点（M3.2）：runtime 以稳定 deviceId（rt-<16hex>）作为 node_id 注册。
-- runtime_nodes.id 为 UUID；node_id 全局唯一；owner_user_id 为签发节点的登录用户。
CREATE TABLE IF NOT EXISTS runtime_nodes (
	id TEXT PRIMARY KEY,
	node_id TEXT NOT NULL UNIQUE,
	owner_user_id TEXT NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	platform TEXT NOT NULL DEFAULT '',
	version TEXT NOT NULL DEFAULT '',
	protocol_version INTEGER NOT NULL DEFAULT 2,
	capabilities TEXT NOT NULL DEFAULT '[]',
	status TEXT NOT NULL DEFAULT 'offline',
	last_seen_at TIMESTAMPTZ,
	connected_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_runtime_nodes_owner
	ON runtime_nodes (owner_user_id, updated_at DESC);
