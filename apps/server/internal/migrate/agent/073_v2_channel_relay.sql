SET search_path TO agent;

-- v2 M4.7：IM / 渠道 ingress 经网关转 v2 节点（PG 073；只新增表/索引，可重复执行）。
--
-- 一行表示一条渠道消息（in=入站请求，out=relay 回复）。channel_message_id 天然幂等键；
-- idempotency_key 与 node_outbox / runtime processed_prompts 的 turn.prompt 键一致。
-- status：accepted（入站待终态）| replied | failed | expired（入站超时）| accepted（out 行初始）。
CREATE TABLE IF NOT EXISTS v2_channel_messages (
	channel_message_id TEXT PRIMARY KEY,          -- "<channel>:<externalMsgId 或 uuid>"；out 行加 out: 前缀
	channel_type       TEXT NOT NULL,
	bot_id             TEXT NOT NULL,
	session_id         TEXT NOT NULL,
	node_id            TEXT NOT NULL DEFAULT '',
	idempotency_key    TEXT NOT NULL UNIQUE,      -- 传给 turn.prompt 的 key（out 行加 :out 后缀）
	direction          TEXT NOT NULL,             -- in | out
	text               TEXT NOT NULL DEFAULT '',
	status             TEXT NOT NULL DEFAULT 'accepted', -- accepted|replied|failed|expired
	created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_v2_channel_messages_session
	ON v2_channel_messages (session_id, created_at DESC);
