package store

// 回放摘要 SQL 投影表达式：把 item.completed 的 payload 收敛成轻量结构（工具名 + 标题短入参 + 短正文），
// 不回传结果/截图等大字段。与 ListMainSessionDeltaPageByTime 的 summary 分支配套，单独成文件便于审读 SQL。
// 列表摘要只拼最小 item.completed：工具名 + 标题短入参 + 短正文，不回传结果/截图等大字段。
const replaySummaryToolInputExpr = `(
	SELECT COALESCE(jsonb_object_agg(si.key, si.val), '{}'::jsonb)
	FROM (
		SELECT key,
			CASE
				WHEN jsonb_typeof(value) = 'string' THEN to_jsonb(left(value#>>'{}', 160))
				WHEN key = ANY (ARRAY['args','files']) AND jsonb_typeof(value) = 'array' THEN (
					SELECT COALESCE(jsonb_agg(to_jsonb(left(elem#>>'{}', 80))), '[]'::jsonb)
					FROM (
						SELECT elem FROM jsonb_array_elements(value) elem
						WHERE jsonb_typeof(elem) = 'string'
						LIMIT 8
					) xs
				)
				ELSE NULL
			END AS val
		FROM jsonb_each(CASE WHEN jsonb_typeof(c->'input') = 'object' THEN c->'input' ELSE '{}'::jsonb END)
		WHERE key = ANY (ARRAY[
			'reason','action','title','nodeId','command','pattern','file_path','path',
			'prompt','description','query','url','skill','args','files'
		])
	) si
	WHERE si.val IS NOT NULL
)`

const replaySummaryPayloadExpr = `jsonb_build_object(
		'type', 'item.completed',
		'kind', 'delta',
		'runId', COALESCE(NULLIF(e.payload_json #>> '{runId}', ''), 'main'),
		'turnId', COALESCE(e.payload_json #>> '{turnId}', ''),
		'agent_name', COALESCE(e.payload_json #>> '{agent_name}', ''),
		'data', jsonb_build_object(
			'index', (CASE WHEN (e.payload_json #>> '{data,index}') ~ '^[0-9]+$'
				THEN (e.payload_json #>> '{data,index}')::int END),
			'itemKind', e.payload_json #>> '{data,itemKind}',
			'scheduledTrigger', e.payload_json #> '{data,scheduledTrigger}',
			'beat', e.payload_json #>> '{data,beat}',
			'message', jsonb_build_object(
				'type', COALESCE(e.payload_json #>> '{data,message,type}', e.payload_json #>> '{data,itemKind}'),
				'message', jsonb_build_object(
					'role', COALESCE(e.payload_json #>> '{data,message,message,role}', e.payload_json #>> '{data,itemKind}'),
					'content', COALESCE((
						SELECT jsonb_agg(
							CASE c->>'type'
								WHEN 'tool_use' THEN jsonb_build_object(
									'type','tool_use',
									'id',c->'id',
									'name',c->'name',
									'title',c->'title',
									'startedAt',c->'startedAt',
									'input', ` + replaySummaryToolInputExpr + `
								)
								WHEN 'tool_result' THEN jsonb_build_object(
									'type','tool_result',
									'tool_use_id',c->'tool_use_id',
									'is_error',c->'is_error',
									'durationMs',c->'durationMs'
								)
								WHEN 'text' THEN jsonb_build_object('type','text','text', left(COALESCE(c->>'text',''), 800))
								WHEN 'thinking' THEN jsonb_build_object('type','thinking','thinking','')
								ELSE jsonb_build_object('type', COALESCE(c->>'type',''))
							END
							ORDER BY ord
						)
						FROM jsonb_array_elements(
							COALESCE(e.payload_json #> '{data,message,message,content}', '[]'::jsonb)
						) WITH ORDINALITY AS t(c, ord)
					), '[]'::jsonb)
				)
			)
		)
	)`
