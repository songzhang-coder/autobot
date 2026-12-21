SET search_path TO agent;

-- v2-node 网关下行离线队列与审计（M3.4，M3-D7 最小实现）。
-- 只新增表，不改旧表；旧代码不读新表，回滚无害。
CREATE TABLE IF NOT EXISTS node_outbox (
	id BIGSERIAL PRIMARY KEY,
	node_id TEXT NOT NULL,
	bot_id TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL,
	seq BIGINT NOT NULL DEFAULT 0,
	idempotency_key TEXT NOT NULL,
	payload_json TEXT NOT NULL DEFAULT '{}',
	status TEXT NOT NULL DEFAULT 'pending',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	delivered_at TIMESTAMPTZ,
	acked_at TIMESTAMPTZ,
	UNIQUE (node_id, idempotency_key)
);

CREATE INDEX IF NOT EXISTS idx_node_outbox_pending
	ON node_outbox (node_id, status, seq);

-- node_audit 只记控制面元信息；detail 禁止落明文凭据或 nv1: 密文。
CREATE TABLE IF NOT EXISTS node_audit (
	id BIGSERIAL PRIMARY KEY,
	node_id TEXT NOT NULL,
	user_id TEXT NOT NULL DEFAULT '',
	event_type TEXT NOT NULL,
	detail TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_node_audit_node_created
	ON node_audit (node_id, created_at DESC);
