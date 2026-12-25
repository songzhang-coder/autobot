// 记忆分层：MEMORY.md 按「每轮是否需要」分三层注入，两个基座共用同一份渲染结果。
//
// L1 常驻（偏好、环境、现状）与 L2 台账（待办、待用户定）逐轮全量注入；
// L3 归档（原话、早报、周报等流水）只给标题索引，模型需要时用 Read 打开对应章节。
package kernel

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"
)

// MemoryTier 章节的注入层。
type MemoryTier int

const (
	// TierAlways 每轮全量：日常决策直接依赖。
	TierAlways MemoryTier = iota
	// TierWorking 每轮全量：工作台账，随推进变化。
	TierWorking
	// TierArchive 只给标题索引，需要时 Read。
	TierArchive
)

// MemoryRenderLimit 注入正文的字符上限；超出时台账降为索引，仍超出则截断。
const MemoryRenderLimit = 64_000

// memoryArchiveMarkers 归档章节标题关键词：流水记录，不逐轮注入。
var memoryArchiveMarkers = []string{"原话", "早报", "周报", "历史"}

// memoryWorkingMarkers 台账章节标题关键词：工作推进要读，逐轮注入。
var memoryWorkingMarkers = []string{"待办", "进行中", "待用户定", "已完成", "台账"}

// MemorySectionDoc 是 MEMORY.md 的一个二级章节；Title 不含 "## " 前缀。
// 首个标题之前的内容记为一个 Title 为空的章节。
type MemorySectionDoc struct {
	Title string
	Body  string
}

// SplitMemory 按 "## " 标题切分记忆正文。没有标题时整份作为一个章节。
func SplitMemory(body string) []MemorySectionDoc {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.TrimRight(body, "\n")
	if strings.TrimSpace(body) == "" {
		return nil
	}
	var docs []MemorySectionDoc
	title := ""
	var buf []string
	flush := func() {
		if title == "" && len(buf) == 0 {
			return
		}
		docs = append(docs, MemorySectionDoc{
			Title: title,
			Body:  strings.TrimRight(strings.Join(buf, "\n"), "\n"),
		})
	}
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "## ") {
			flush()
			title = strings.TrimSpace(strings.TrimPrefix(line, "## "))
			buf = nil
			continue
		}
		buf = append(buf, line)
	}
	flush()
	return docs
}

// MemoryTierOf 按标题关键词判定章节所属层；未知标题按常驻处理，避免内容消失。
func MemoryTierOf(doc MemorySectionDoc) MemoryTier {
	title := doc.Title
	if title == "" {
		return TierAlways
	}
	for _, marker := range memoryArchiveMarkers {
		if strings.Contains(title, marker) {
			return TierArchive
		}
	}
	for _, marker := range memoryWorkingMarkers {
		if strings.Contains(title, marker) {
			return TierWorking
		}
	}
	return TierAlways
}

// MemoryDocsOfTier 取出指定层的章节（顺序不变）。
func MemoryDocsOfTier(docs []MemorySectionDoc, tier MemoryTier) []MemorySectionDoc {
	if len(docs) == 0 {
		return nil
	}
	out := make([]MemorySectionDoc, 0, len(docs))
	for _, doc := range docs {
		if MemoryTierOf(doc) == tier {
			out = append(out, doc)
		}
	}
	return out
}

// RenderMemoryAlways 常驻段全文，供 Cursor `.cursor/rules` 快照。
func RenderMemoryAlways(docs []MemorySectionDoc) string {
	always := MemoryDocsOfTier(docs, TierAlways)
	if len(always) == 0 {
		return ""
	}
	tiers := make([]MemoryTier, len(always))
	for i := range tiers {
		tiers[i] = TierAlways
	}
	body, _ := renderMemoryDocs(always, tiers)
	return body
}

// MemoryAlwaysFingerprint 常驻段指纹：Cursor 据此决定是否跳过 resume 走 session/new。
func MemoryAlwaysFingerprint(docs []MemorySectionDoc) string {
	return MemoryFingerprint(MemoryDocsOfTier(docs, TierAlways))
}

// RenderMemoryCursorPrompt 生成 Cursor 逐轮前缀：台账全文 + 归档索引（常驻已进 rules）。
func RenderMemoryCursorPrompt(docs []MemorySectionDoc) (body string, demoted bool) {
	if len(docs) == 0 {
		return "", false
	}
	kept := make([]MemorySectionDoc, 0, len(docs))
	tiers := make([]MemoryTier, 0, len(docs))
	for _, doc := range docs {
		switch MemoryTierOf(doc) {
		case TierAlways:
			continue
		case TierWorking:
			kept = append(kept, doc)
			tiers = append(tiers, TierWorking)
		case TierArchive:
			kept = append(kept, doc)
			tiers = append(tiers, TierArchive)
		}
	}
	if len(kept) == 0 {
		return "", false
	}
	body, demoted = renderMemoryDocs(kept, tiers)
	if utf8.RuneCountInString(body) <= MemoryRenderLimit {
		return body, demoted
	}
	for i := range tiers {
		if tiers[i] == TierWorking {
			tiers[i] = TierArchive
		}
	}
	body, demoted = renderMemoryDocs(kept, tiers)
	if utf8.RuneCountInString(body) > MemoryRenderLimit {
		body = truncateMemoryBody(body)
	}
	return body, true
}

// RenderMemory 生成注入正文。tierOf 为 nil 时用 MemoryTierOf。
// 返回 demoted：有章节只给了索引，说明注入的不是全文，写回前需自行 Read。
func RenderMemory(docs []MemorySectionDoc, tierOf func(MemorySectionDoc) MemoryTier) (body string, demoted bool) {
	if len(docs) == 0 {
		return "", false
	}
	if tierOf == nil {
		tierOf = MemoryTierOf
	}
	tiers := make([]MemoryTier, len(docs))
	for i, doc := range docs {
		tiers[i] = tierOf(doc)
	}
	body, demoted = renderMemoryDocs(docs, tiers)
	if utf8.RuneCountInString(body) <= MemoryRenderLimit {
		return body, demoted
	}
	// 超预算：台账也转索引，优先保住常驻段。
	for i := range tiers {
		if tiers[i] == TierWorking {
			tiers[i] = TierArchive
		}
	}
	body, demoted = renderMemoryDocs(docs, tiers)
	if utf8.RuneCountInString(body) > MemoryRenderLimit {
		body = truncateMemoryBody(body)
	}
	return body, true
}

// renderMemoryDocs 按层渲染：常驻与台账出全文，归档只出标题索引。
func renderMemoryDocs(docs []MemorySectionDoc, tiers []MemoryTier) (string, bool) {
	var b strings.Builder
	type archiveEntry struct {
		title string
		chars int
	}
	var archive []archiveEntry
	for i, doc := range docs {
		if tiers[i] == TierArchive && doc.Title != "" {
			archive = append(archive, archiveEntry{title: doc.Title, chars: utf8.RuneCountInString(doc.Body)})
			continue
		}
		if doc.Title != "" {
			b.WriteString("## ")
			b.WriteString(doc.Title)
			b.WriteByte('\n')
		}
		if doc.Body != "" {
			b.WriteString(doc.Body)
			b.WriteByte('\n')
		}
	}
	if len(archive) == 0 {
		return strings.TrimRight(b.String(), "\n"), false
	}
	b.WriteString("\n## 归档（按需读取）\n")
	b.WriteString("以下章节不逐轮注入：需要时用 Read 打开上面 Path 指向的文件，按章节标题定位。\n")
	for _, entry := range archive {
		fmt.Fprintf(&b, "- %s · %d 字符\n", entry.title, entry.chars)
	}
	return strings.TrimRight(b.String(), "\n"), true
}

func truncateMemoryBody(body string) string {
	runes := []rune(body)
	if len(runes) <= MemoryRenderLimit {
		return body
	}
	cut := string(runes[:MemoryRenderLimit])
	if i := strings.LastIndex(cut, "\n"); i > 0 {
		cut = cut[:i]
	}
	return cut + "\n\n[记忆超出注入预算，其余内容用 Read 读取本文件]"
}

// MemoryFingerprint 分层内容指纹：基座据此判断是否需要重建自己的投递物。
func MemoryFingerprint(docs []MemorySectionDoc) string {
	h := sha256.New()
	for _, doc := range docs {
		h.Write([]byte(doc.Title))
		h.Write([]byte{0})
		h.Write([]byte(doc.Body))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// JoinMemory 把章节写回 MEMORY.md 正文；Title 为空的章节作为文首 preamble。
func JoinMemory(docs []MemorySectionDoc) string {
	if len(docs) == 0 {
		return ""
	}
	var b strings.Builder
	for i, doc := range docs {
		if i > 0 {
			b.WriteByte('\n')
		}
		if doc.Title != "" {
			b.WriteString("## ")
			b.WriteString(doc.Title)
			b.WriteByte('\n')
		}
		if doc.Body != "" {
			b.WriteString(doc.Body)
			if !strings.HasSuffix(doc.Body, "\n") {
				b.WriteByte('\n')
			}
		}
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// UpsertMemorySection 替换或追加指定二级标题的章节正文。
func UpsertMemorySection(body, title, sectionBody string) string {
	title = strings.TrimSpace(title)
	sectionBody = strings.TrimRight(sectionBody, "\n")
	if title == "" {
		return body
	}
	docs := SplitMemory(body)
	for i, doc := range docs {
		if doc.Title == title {
			docs[i].Body = sectionBody
			return JoinMemory(docs)
		}
	}
	docs = append(docs, MemorySectionDoc{Title: title, Body: sectionBody})
	return JoinMemory(docs)
}

// SearchMemoryDocs 按关键词在记忆章节里查原文：标题命中优先，其次正文命中次数；
// 返回最相关的若干章节正文（拼好的可读文本），没有命中返回空串。
// 给单次模型调用的记忆查询工具用：只读、按需、限量。
func SearchMemoryDocs(body, query string, limit int) string {
	terms := memoryQueryTerms(query)
	if len(terms) == 0 {
		return ""
	}
	type hit struct {
		doc   MemorySectionDoc
		score int
		order int
	}
	var hits []hit
	for i, doc := range SplitMemory(body) {
		score := 0
		for _, term := range terms {
			if strings.Contains(doc.Title, term) {
				score += 3
			}
			score += strings.Count(doc.Body, term)
		}
		if score > 0 {
			hits = append(hits, hit{doc: doc, score: score, order: i})
		}
	}
	if len(hits) == 0 {
		return ""
	}
	// 按得分降序、同分按原顺序；章节数小，直接插入排序。
	for i := 1; i < len(hits); i++ {
		for j := i; j > 0 && (hits[j].score > hits[j-1].score ||
			hits[j].score == hits[j-1].score && hits[j].order < hits[j-1].order); j-- {
			hits[j], hits[j-1] = hits[j-1], hits[j]
		}
	}
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	var b strings.Builder
	for _, h := range hits {
		if h.doc.Title != "" {
			b.WriteString("## ")
			b.WriteString(h.doc.Title)
			b.WriteByte('\n')
		}
		b.WriteString(h.doc.Body)
		b.WriteString("\n\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// memoryQueryTerms 把查询拆成关键词：整句优先，另按空白与标点切碎，长中文串再切二元词组补召回。
func memoryQueryTerms(query string) []string {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	seen := map[string]struct{}{query: {}}
	terms := []string{query}
	var run []rune
	flush := func() {
		if len(run) < 2 {
			run = nil
			return
		}
		word := string(run)
		run = nil
		if _, ok := seen[word]; !ok {
			seen[word] = struct{}{}
			terms = append(terms, word)
		}
		for i := 0; i+2 <= len([]rune(word)); i++ {
			r := []rune(word)
			bigram := string(r[i : i+2])
			if _, ok := seen[bigram]; !ok {
				seen[bigram] = struct{}{}
				terms = append(terms, bigram)
			}
		}
	}
	for _, r := range query {
		if r == ' ' || r == '\t' || r == '\n' || strings.ContainsRune("，。；：、,.?!！？;:", r) {
			flush()
			continue
		}
		run = append(run, r)
	}
	flush()
	return terms
}

// MemorySectionBody 读取指定二级标题的正文；没有则返回空串。
func MemorySectionBody(body, title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return ""
	}
	for _, doc := range SplitMemory(body) {
		if doc.Title == title {
			return strings.TrimSpace(doc.Body)
		}
	}
	return ""
}
