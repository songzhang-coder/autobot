SET search_path TO agent;

-- M5.4 / S6：模型凭据轮转（手动 + 到期告警）。
-- 只给既有 llm_providers 表加列，不改旧列/旧语义；旧代码不读新列，回滚无害。
--   key_version     : 凭据版本，每次手动轮转 +1；既有行默认 1（与轮转前所有帧里硬编码的 keyVersion=1 一致）。
--   key_rotated_at  : 最近一次轮转时间。
--   key_expires_at  : 到期时间（默认轮转时刻 + 90 天，用于到期告警与 --v2-doctor）。
ALTER TABLE IF EXISTS llm_providers ADD COLUMN IF NOT EXISTS key_version BIGINT NOT NULL DEFAULT 1;
ALTER TABLE IF EXISTS llm_providers ADD COLUMN IF NOT EXISTS key_rotated_at TIMESTAMPTZ;
ALTER TABLE IF EXISTS llm_providers ADD COLUMN IF NOT EXISTS key_expires_at TIMESTAMPTZ;
