package store

// 回放行去重助手：同一 item 下标可能有多次写入（重跑/修正），LatestReplayRows 只保留最后写入的一行。
// LatestReplayRows 每个下标只留最后写入的一行，保持下标升序。
func LatestReplayRows(rows []replayDeltaRow) []replayDeltaRow {
	out := make([]replayDeltaRow, 0, len(rows))
	byIndex := make(map[int]int, len(rows))
	for _, row := range rows {
		at, seen := byIndex[row.Index]
		if !seen {
			byIndex[row.Index] = len(out)
			out = append(out, row)
			continue
		}
		if laterReplayRow(row, out[at]) {
			out[at] = row
		}
	}
	return out
}

func laterReplayRow(a, b replayDeltaRow) bool {
	if a.CreatedAt != b.CreatedAt {
		return a.CreatedAt > b.CreatedAt
	}
	return a.ID > b.ID
}
