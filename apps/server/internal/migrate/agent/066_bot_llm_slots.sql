SET search_path TO agent;

-- 助手绑定的模型插槽：主模型一条 plugin/slotId，长任务池为 JSON 数组，rr 为轮询下标。
ALTER TABLE bots ADD COLUMN IF NOT EXISTS llm_slot TEXT NOT NULL DEFAULT '';
ALTER TABLE bots ADD COLUMN IF NOT EXISTS subtask_llm_slots TEXT NOT NULL DEFAULT '';
ALTER TABLE bots ADD COLUMN IF NOT EXISTS subtask_llm_rr INTEGER NOT NULL DEFAULT 0;

-- 本尊会话里旧的目录行 id 写成 llm/<id>。
UPDATE bots b
SET llm_slot = 'llm/' || trim(both '"' from COALESCE(o.env_json->>'LLM_PROVIDER_ID', ''))
FROM session_overrides o
WHERE o.session_id = b.session_id
  AND COALESCE(b.llm_slot, '') = ''
  AND NULLIF(trim(both '"' from COALESCE(o.env_json->>'LLM_PROVIDER_ID', '')), '') IS NOT NULL;

UPDATE bots b
SET subtask_llm_slots = (
  SELECT COALESCE(json_agg('llm/' || trim(both '"' from elem #>> '{}'))::text, '')
  FROM json_array_elements(
    CASE
      WHEN left(trim(COALESCE(o.env_json->>'LLM_SUBTASK_PROVIDER_ID', '')), 1) = '['
        THEN (o.env_json->>'LLM_SUBTASK_PROVIDER_ID')::json
      WHEN NULLIF(trim(both '"' from COALESCE(o.env_json->>'LLM_SUBTASK_PROVIDER_ID', '')), '') IS NOT NULL
        THEN json_build_array(trim(both '"' from o.env_json->>'LLM_SUBTASK_PROVIDER_ID'))
      ELSE '[]'::json
    END
  ) AS elem
)
FROM session_overrides o
WHERE o.session_id = b.session_id
  AND COALESCE(b.subtask_llm_slots, '') = ''
  AND NULLIF(trim(both '"' from COALESCE(o.env_json->>'LLM_SUBTASK_PROVIDER_ID', '')), '') IS NOT NULL;

UPDATE bots b
SET subtask_llm_rr = COALESCE(NULLIF(trim(both '"' from COALESCE(o.env_json->>'LLM_SUBTASK_PROVIDER_RR', '')), '')::integer, 0)
FROM session_overrides o
WHERE o.session_id = b.session_id
  AND b.subtask_llm_rr = 0
  AND NULLIF(trim(both '"' from COALESCE(o.env_json->>'LLM_SUBTASK_PROVIDER_RR', '')), '') IS NOT NULL;
