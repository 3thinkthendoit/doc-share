// Package rag 基于向量 + 全文混合召回的知识库检索：Markdown 标题感知分块、
// 有界队列异步向量化（doc_chunks + pgvector）、RRF 融合召回。只在 PostgreSQL 上启用。
//
// 权限原则与 search 包一致：本包只产出「文档 ID + 片段」，调用方必须回表并套 ScopeQuery 兜底。
package rag

import (
	"strings"
	"unicode/utf8"
)

const (
	chunkTarget   = 1000 // 单块目标字符数（按 rune 计）
	chunkOverlap  = 150  // 相邻块重叠，避免答案恰好被切断
	MinChunkRunes = 20   // 短于此的块不单独成块，并入下一块
)

// Chunk 一个向量化的文本块。Heading 是所属标题路径（"A > B"），会拼进向量文本给模型定位。
type Chunk struct {
	Index   int
	Heading string
	Text    string // 已带标题前缀的最终向量化文本
}

// ChunkMarkdown 按标题层级切分 Markdown：标题行开启新块；标题下正文超过 chunkTarget 再按段落滑窗。
// 切分优先在段落边界（空行）进行，其次在句末标点，最后才硬切，保证每块语义完整。
func ChunkMarkdown(content string) []Chunk {
	var chunks []Chunk
	var path []string // 当前标题路径
	var buf []string  // 当前标题节内累积的段落
	bufRunes := 0
	heading := func() string { return strings.Join(path, " > ") }

	// flush 落盘当前标题节内累积的正文。final 标记文档末次 flush：
	// 整篇只剩一个短节时也要兜底成块——检索内容宁可过碎，不能整篇丢失。
	flush := func(final bool) {
		if bufRunes == 0 {
			return
		}
		body := strings.Trim(strings.Join(buf, "\n\n"), "\n")
		if utf8.RuneCountInString(body) < MinChunkRunes {
			// 过短的节不单独成块，但内容不能丢（「待补充」「见下文」、纯链接行也要能被检索到）：
			// 有上一块则追加到末块；处于文档开头则保留 buf，随下一节一起成块
			if n := len(chunks); n > 0 {
				chunks[n-1].Text += "\n\n" + body
				buf, bufRunes = nil, 0
				return
			}
			if !final {
				return
			}
			// final：文档再无后续内容，短节并入无处可去，兜底独立成块
		}
		buf, bufRunes = nil, 0
		chunks = append(chunks, slide(body, heading())...)
	}

	for _, para := range strings.Split(content, "\n\n") {
		parts := strings.SplitN(para, "\n", 2)
		line := strings.TrimSpace(parts[0])
		if level := headingLevel(line); level > 0 {
			flush(false)
			title := strings.TrimSpace(line[level:])
			if title != "" {
				// 新的 level 级标题：截掉更深层级的旧路径，再追加本标题
				if len(path) >= level {
					path = path[:level-1]
				}
				path = append(path, title)
			}
			// 标题与正文在同一 \n\n 段（无空行分隔）时，剩余行是该节的正文，不能随标题一起被丢
			if len(parts) == 2 {
				if rest := strings.TrimRight(parts[1], "\n"); strings.TrimSpace(rest) != "" {
					buf = append(buf, rest)
					bufRunes += utf8.RuneCountInString(rest)
				}
			}
			continue
		}
		buf = append(buf, para)
		bufRunes += utf8.RuneCountInString(para)
		if bufRunes >= chunkTarget {
			flush(false)
		}
	}
	flush(true)

	for i := range chunks {
		chunks[i].Index = i
	}
	return chunks
}

// headingLevel 返回 ATX 标题级别（1~6），非标题返回 0。
func headingLevel(line string) int {
	n := 0
	for n < len(line) && line[n] == '#' && n < 6 {
		n++
	}
	if n == 0 || n >= len(line) || line[n] != ' ' {
		return 0
	}
	return n
}

// slide 把一段超过目标长度的正文切成带重叠的窗口；不超过目标长度时原样返回一块。
func slide(body, heading string) []Chunk {
	if utf8.RuneCountInString(body) <= chunkTarget {
		return []Chunk{{Heading: heading, Text: withHeading(heading, body)}}
	}
	var out []Chunk
	runes := []rune(body)
	for start := 0; start < len(runes); {
		end := start + chunkTarget
		if end >= len(runes) {
			end = len(runes)
		} else {
			if cut := bestCut(runes[start:end]); cut > chunkTarget/2 {
				end = start + cut
			}
		}
		text := strings.TrimSpace(string(runes[start:end]))
		out = append(out, Chunk{Heading: heading, Text: withHeading(heading, text)})
		if end >= len(runes) {
			break
		}
		start = end - chunkOverlap
		if start <= 0 || start >= len(runes) {
			break
		}
	}
	return out
}

// bestCut 在窗口尾部向前找段落 / 句末边界，返回更自然的截断长度（相对窗口起点）。
func bestCut(window []rune) int {
	for i := len(window) - 1; i >= 0; i-- {
		switch window[i] {
		case '\n':
			// 段内换行优先
			return i + 1
		case '。', '！', '？', '.', '!', '?', ';', '；':
			if i+1 < len(window) {
				return i + 1
			}
		}
	}
	return len(window)
}

// withHeading 把标题路径作为上下文前缀拼进向量文本，使脱离正文的块仍可被标题语义命中。
func withHeading(heading, body string) string {
	if heading == "" {
		return body
	}
	return heading + "\n" + body
}

// RRF 倒数排名融合：多路召回各有自己的相似度尺度，无法直接比较，RRF 只用名次，天然可比。
// k 为平滑常数（文献取 60），名次靠前的贡献大但不至于压倒其它路。
func RRF(rankings [][]uint, k float64, topK int) []uint {
	type accum struct {
		score float64
		first int // 首次出现顺序，作为同分时的稳定排序依据
	}
	order := []uint{}
	seen := map[uint]*accum{}
	for _, ranking := range rankings {
		for rank, id := range ranking {
			s := 1 / (k + float64(rank+1))
			if a, ok := seen[id]; ok {
				a.score += s
				continue
			}
			a := &accum{score: s, first: len(order)}
			seen[id] = a
			order = append(order, id)
		}
	}
	out := order
	// 插入排序：候选规模很小（几倍 topK）
	for i := 1; i < len(out); i++ {
		for j := i; j > 0; j-- {
			a, b := seen[out[j-1]], seen[out[j]]
			if a.score > b.score || (a.score == b.score && a.first <= b.first) {
				break
			}
			out[j-1], out[j] = out[j], out[j-1]
		}
	}
	if topK > 0 && len(out) > topK {
		out = out[:topK]
	}
	return out
}
