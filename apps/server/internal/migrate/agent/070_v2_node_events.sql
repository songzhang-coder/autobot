SET search_path TO agent;

-- v2 M4.1：网关侧 turn.event 持久化、会话绑定与回放（M4-D3：只新增表/索引，可重复执行）。
--
-- v2_node_sessions：网关会话（sessions.id）与 v2 节点/bot 的绑定，runtime 下发 sessionId 默认同 session_id。
-- v2_node_bot_cursor：按 bot 分配单调 bot_seq（UPSERT 行锁串行化；重复 eventId 不消耗序号）。
-- v2_node_events：turn.event 权威日志（event_id 为跨网关重启幂等键），供回放 API 与 M4.5 sync.pull 使用。
CREATE TABLE IF NOT EXISTS v2_node_sessions (
	session_id          TEXT PRIMARY KEY,
	owner_user_id       TEXT NOT NULL,
	bot_id              TEXT NOT NULL,
	node_id             TEXT NOT NULL,
	runtime_session_id  TEXT NOT NULL DEFAULT '',
	title               TEXT NOT NULL DEFAULT '',
	created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_v2_node_sessions_owner_bot
	ON v2_node_sessions (owner_user_id, bot_id, updated_at DESC);

CREATE TABLE IF NOT EXISTS v2_node_bot_cursor (
	bot_id      TEXT PRIMARY KEY,
	last_seq    BIGINT NOT NULL DEFAULT 0,
	updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS v2_node_events (
	event_id     TEXT PRIMARY KEY,
	bot_id       TEXT NOT NULL,
	bot_seq      BIGINT NOT NULL,
	node_id      TEXT NOT NULL,
	session_id   TEXT NOT NULL,
	run_id       TEXT NOT NULL,
	seq          BIGINT NOT NULL,
	kind         TEXT NOT NULL,
	event_type   TEXT NOT NULL,
	payload_json JSONB NOT NULL,
	created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	UNIQUE (bot_id, bot_seq)
);

CREATE INDEX IF NOT EXISTS idx_v2_node_events_bot_seq
	ON v2_node_events (bot_id, bot_seq);

CREATE INDEX IF NOT EXISTS idx_v2_node_events_session_created
	ON v2_node_events (session_id, created_at, bot_seq);
