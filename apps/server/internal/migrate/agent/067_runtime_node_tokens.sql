SET search_path TO agent;

-- v2-node 节点令牌（M3.2）：明文只在签发 API 响应中出现一次；
-- 库内只存 SHA-256(token) 与 token_prefix（前 8 字符）。默认不过期（expires_at 为空），可吊销/轮换。
CREATE TABLE IF NOT EXISTS runtime_node_tokens (
	id TEXT PRIMARY KEY,
	node_id TEXT NOT NULL REFERENCES runtime_nodes(node_id) ON DELETE CASCADE,
	token_hash TEXT NOT NULL UNIQUE,
	token_prefix TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	last_used_at TIMESTAMPTZ,
	revoked_at TIMESTAMPTZ,
	expires_at TIMESTAMPTZ,
	rotated_from TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_runtime_node_tokens_node
	ON runtime_node_tokens (node_id, created_at DESC);
