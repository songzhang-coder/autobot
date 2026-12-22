SET search_path TO agent;

-- M4.6 运维与安全补强（限量清理 / 审计查询 / 节点审计分页）。
-- 只新增索引，不改旧表；旧代码不读新索引，回滚无害。
CREATE INDEX IF NOT EXISTS idx_node_outbox_status_acked
	ON node_outbox (status, acked_at);

CREATE INDEX IF NOT EXISTS idx_node_audit_type_created
	ON node_audit (event_type, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_node_audit_node_id_desc
	ON node_audit (node_id, id DESC);
