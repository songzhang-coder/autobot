SET search_path TO agent;

-- v2 / R12（O2a）：第一方 IM 通道信任链（配对码 + 白名单 + 入站幂等 + 审计）。
-- 只新增表/索引，可重复执行；不改任何既有表，旧代码不读新表，回滚无害。
--
-- 隐私口径（逐表）：
--   * channel_im_senders：只存 sender 哈希（sha256 前 32 hex），不存 senderId 原文；
--   * channel_im_messages：message_id 保存外部 messageId 原文，仅作内部去重键，不对外展示、不进审计；
--   * channel_im_audit：只存 sender/message 哈希、outcome 与原因码，不存正文或原始 id。

-- 每个 bot 的发送者状态机：pending（已发配对码）→ allowed（owner 批准）→ blocked（撤销）。
CREATE TABLE IF NOT EXISTS channel_im_senders (
	channel            TEXT NOT NULL,
	bot_id             TEXT NOT NULL,
	sender_hash        TEXT NOT NULL,                                  -- sha256("autoai-im-sender\0<channel>\0<senderId>")[:32]
	status             TEXT NOT NULL DEFAULT 'pending',                -- pending | allowed | blocked
	pairing_hash       TEXT NOT NULL DEFAULT '',                       -- 配对码 sha256（不回显明文、不存明文）
	pairing_issued_at  TIMESTAMPTZ,
	pairing_expires_at TIMESTAMPTZ,
	pairing_attempts   INT NOT NULL DEFAULT 0,                         -- 拒绝批准次数（只计数，便于发现爆破）
	label              TEXT NOT NULL DEFAULT '',                        -- 可选展示名（用户自己填，不含外部 id）
	created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	approved_at        TIMESTAMPTZ,
	last_seen_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	PRIMARY KEY (channel, bot_id, sender_hash)
);
CREATE INDEX IF NOT EXISTS idx_channel_im_senders_bot_status
	ON channel_im_senders (bot_id, status, last_seen_at DESC);
-- 批准按 (bot, 配对码哈希) 定位，唯一索引保证一个码不能同时批两个 sender。
CREATE UNIQUE INDEX IF NOT EXISTS idx_channel_im_senders_pairing
	ON channel_im_senders (bot_id, pairing_hash) WHERE pairing_hash <> '';

-- 入站幂等：同 (channel, bot, messageId) 只触发一次 turn。
CREATE TABLE IF NOT EXISTS channel_im_messages (
	channel     TEXT NOT NULL,
	bot_id      TEXT NOT NULL,
	message_id  TEXT NOT NULL,                                          -- 外部 messageId 原文（仅内部去重键；不对外展示、不进审计）
	sender_hash TEXT NOT NULL,
	status      TEXT NOT NULL DEFAULT 'accepted',                        -- accepted | dispatched | rate_limited | failed
	run_id      TEXT NOT NULL DEFAULT '',
	created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	PRIMARY KEY (channel, bot_id, message_id)
);
CREATE INDEX IF NOT EXISTS idx_channel_im_messages_bot_created
	ON channel_im_messages (bot_id, created_at DESC);

-- 审计：只有哈希与结果码，无正文。
CREATE TABLE IF NOT EXISTS channel_im_audit (
	id           BIGSERIAL PRIMARY KEY,
	channel      TEXT NOT NULL,
	bot_id       TEXT NOT NULL,
	sender_hash  TEXT NOT NULL DEFAULT '',
	message_hash TEXT NOT NULL DEFAULT '',
	outcome      TEXT NOT NULL,   -- accepted | duplicate | rate_limited | pairing_required | pairing_approved | pairing_denied | pairing_revoked | blocked | failed
	detail       TEXT NOT NULL DEFAULT '',  -- 只放原因码/计数（如 limit=10/60s），不放正文
	created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_channel_im_audit_bot_created
	ON channel_im_audit (bot_id, created_at DESC);
