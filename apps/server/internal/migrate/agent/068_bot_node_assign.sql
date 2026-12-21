SET search_path TO agent;

-- v2-node bot 分配（M3.3）：bot 归属到节点、租约与配置版本。
-- 只加带默认值的列；旧代码不读新列，回滚无害。
ALTER TABLE bots ADD COLUMN IF NOT EXISTS owner_node_id TEXT NOT NULL DEFAULT '';
ALTER TABLE bots ADD COLUMN IF NOT EXISTS lease_expires_at TIMESTAMPTZ;
ALTER TABLE bots ADD COLUMN IF NOT EXISTS config_version BIGINT NOT NULL DEFAULT 1;

CREATE INDEX IF NOT EXISTS idx_bots_owner_node_lease
	ON bots (owner_node_id, lease_expires_at);
