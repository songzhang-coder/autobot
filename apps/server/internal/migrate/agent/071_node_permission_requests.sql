SET search_path TO agent;

-- v2 M4.4：浏览器权限确认转发（PG 071；M4-D3：只新增表/索引，可重复执行）。
--
-- runtime 在 permissionPolicy=ask 时对 write_file/exec 发 permission.request；
-- 网关落待决行并推给会话浏览器，浏览器 permission.response 经网关回 permission.response。
-- 超时/离线/无浏览器一律拒绝（decision=deny），不改旧表。
CREATE TABLE IF NOT EXISTS v2_node_permission_requests (
	request_id    TEXT PRIMARY KEY,            -- runtime requestId（进程内唯一）
	node_id       TEXT NOT NULL,
	bot_id        TEXT NOT NULL DEFAULT '',
	session_id    TEXT NOT NULL DEFAULT '',
	run_id        TEXT NOT NULL DEFAULT '',
	tool          TEXT NOT NULL,
	payload_json  JSONB NOT NULL DEFAULT '{}', -- {argv?, reason?}（不含凭据；审计不写 argv）
	status        TEXT NOT NULL DEFAULT 'pending', -- pending|allowed|denied|expired|cancelled
	decision      TEXT NOT NULL DEFAULT '',    -- allow|deny
	decided_by    TEXT NOT NULL DEFAULT '',    -- 用户 id 或 timeout/no_browser（不写 token）
	expires_at    TIMESTAMPTZ NOT NULL,
	created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	decided_at    TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_v2_node_perm_pending
	ON v2_node_permission_requests (session_id, status, expires_at);

CREATE INDEX IF NOT EXISTS idx_v2_node_perm_node
	ON v2_node_permission_requests (node_id, status);
