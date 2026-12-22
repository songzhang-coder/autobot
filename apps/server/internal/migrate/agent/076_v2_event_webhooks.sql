SET search_path TO agent;

-- v2 R10 / O4a：签名 webhook 入口（HMAC-SHA256 + 时间戳窗口 + 幂等键 + 重放拒绝 + 每 bot 限流）。
--
-- 只新增表/索引，可重复执行：
--   bot_event_hooks     每 bot 一条 webhook 凭据（密文由网关 secretbox 封装；窗口/限流可覆盖默认）
--   bot_event_deliveries 一次已接受的入站事件；UNIQUE(bot_id,event_id) 是幂等键
--   bot_event_replays   已验签通过的请求指纹（同签名重放直接拒绝）
CREATE TABLE IF NOT EXISTS bot_event_hooks (
	bot_id         TEXT PRIMARY KEY,
	owner_user_id  TEXT NOT NULL,
	secret_enc     TEXT NOT NULL,                       -- secretbox 密文（AAD = webhook:<botId>）
	window_sec     INTEGER NOT NULL DEFAULT 300,        -- 时间戳允许偏差（秒）
	rate_per_min   INTEGER NOT NULL DEFAULT 30,         -- 每 bot 每分钟上限
	enabled        BOOLEAN NOT NULL DEFAULT TRUE,
	created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	rotated_at     TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS bot_event_deliveries (
	delivery_id  TEXT PRIMARY KEY,
	bot_id       TEXT NOT NULL,
	event_id     TEXT NOT NULL,
	trigger      TEXT NOT NULL DEFAULT 'event',
	text         TEXT NOT NULL DEFAULT '',
	status       TEXT NOT NULL DEFAULT 'queued',        -- queued | delivered | failed
	node_id      TEXT NOT NULL DEFAULT '',
	attempts     INTEGER NOT NULL DEFAULT 0,
	last_error   TEXT NOT NULL DEFAULT '',
	created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	delivered_at TIMESTAMPTZ,
	UNIQUE (bot_id, event_id)
);
CREATE INDEX IF NOT EXISTS idx_bot_event_deliveries_status
	ON bot_event_deliveries (status, created_at);

CREATE TABLE IF NOT EXISTS bot_event_replays (
	fingerprint TEXT PRIMARY KEY,                       -- sha256(timestamp + "." + signature + "." + body)
	bot_id      TEXT NOT NULL,
	seen_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_bot_event_replays_seen
	ON bot_event_replays (seen_at);
