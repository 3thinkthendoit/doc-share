package rag

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestChunkMarkdownHeadingAware(t *testing.T) {
	doc := "# 总标题\n\nintro\n\n## 一章\n\n" + strings.Repeat("甲", 300) +
		"\n\n### 小节\n\n" + strings.Repeat("乙", 300) + "\n\n## 二章\n\n" + strings.Repeat("丙", 300)
	chunks := ChunkMarkdown(doc)
	if len(chunks) < 3 {
		t.Fatalf("应按标题切出至少 3 块，实际 %d", len(chunks))
	}
	var found bool
	for i, c := range chunks {
		if c.Index != i {
			t.Fatalf("Index 应连续: %d != %d", c.Index, i)
		}
		if !strings.HasPrefix(c.Text, c.Heading+"\n") {
			t.Fatalf("块 %d 应以标题路径开头: %q", i, c.Text[:20])
		}
		if c.Heading == "总标题 > 一章 > 小节" && strings.Contains(c.Text, "乙") {
			found = true
		}
		if strings.Contains(c.Text, "乙") && strings.Contains(c.Text, "丙") {
			t.Fatal("不同章节不应混在同一块")
		}
	}
	if !found {
		t.Fatal("三级标题路径应为「总标题 > 一章 > 小节」")
	}
}

func TestChunkMarkdownLongParagraphOverlap(t *testing.T) {
	body := strings.Repeat("一二三四五六七八九十。", 300) // 3000 字无标题
	chunks := ChunkMarkdown(body)
	if len(chunks) < 3 {
		t.Fatalf("长段落应切成多块，实际 %d", len(chunks))
	}
	for i, c := range chunks {
		if n := utf8.RuneCountInString(c.Text); n > chunkTarget+10 {
			t.Fatalf("块 %d 超长: %d", i, n)
		}
	}
	// 相邻块有重叠：后一块开头应出现在前一块尾部
	for i := 1; i < len(chunks); i++ {
		head := string([]rune(chunks[i].Text)[:20])
		if !strings.Contains(chunks[i-1].Text, head) {
			t.Fatalf("块 %d 与前一块应重叠", i)
		}
	}
}

func TestChunkMarkdownShortSectionMerges(t *testing.T) {
	// 整篇只有标题 + 过短正文：没有可并入的块，但内容不能整篇丢失，兜底成一块
	if got := ChunkMarkdown("# 标题\n\n短"); len(got) != 1 || !strings.Contains(got[0].Text, "短") {
		t.Fatalf("整篇过短应兜底成一块且不丢内容: %d 块", len(got))
	}
	// 标题下的短节要并入上一块，内容不能丢
	got := ChunkMarkdown("# 文档\n\n## 第一节\n\n" + strings.Repeat("正文内容足够长。", 6) + "\n\n## 第二节\n\n待补充")
	if len(got) != 1 {
		t.Fatalf("短节应并入上一块，实际 %d 块", len(got))
	}
	if !strings.Contains(got[0].Text, "待补充") {
		t.Fatalf("短节内容丢失: %q", got[0].Text)
	}
	// 文档开头的短正文没有上一块，随下一节一起成块
	got = ChunkMarkdown("# 文档\n\n## 前言\n\n短\n\n## 正文\n\n" + strings.Repeat("正文内容足够长。", 6))
	if len(got) != 1 || !strings.Contains(got[0].Text, "短") {
		t.Fatalf("开头短节应随下一节成块: %d 块", len(got))
	}
}

func TestChunkMarkdownHeadingSameParagraph(t *testing.T) {
	// 回归：标题与正文在同一 \n\n 段（无空行分隔）时，正文曾被整段丢弃导致 0 块
	content := "# 文档\n\n## 概述\n" + strings.Repeat("这一节故意写得比较长。", 10) + "\n\n## 备注\n一句话。"
	got := ChunkMarkdown(content)
	if len(got) == 0 {
		t.Fatal("标题同行正文被丢弃：分块数为 0")
	}
	all := strings.Join(func() []string {
		out := make([]string, len(got))
		for i, c := range got {
			out[i] = c.Text
		}
		return out
	}(), "\n")
	if !strings.Contains(all, "这一节故意写得比较长") {
		t.Fatalf("标题同行的正文丢失: %q", all)
	}
	if !strings.Contains(all, "一句话") {
		t.Fatalf("短备注应并入相邻块: %q", all)
	}
}

func TestRRF(t *testing.T) {
	// 两路都命中 id=1，应排第一；只在一路出现的靠后；topK 截断
	got := RRF([][]uint{{2, 1, 3}, {1, 4}}, 60, 10)
	if len(got) != 4 || got[0] != 1 {
		t.Fatalf("RRF 结果错误: %v", got)
	}
	if got := RRF([][]uint{{5, 6, 7}}, 60, 2); len(got) != 2 || got[0] != 5 {
		t.Fatalf("topK 截断错误: %v", got)
	}
	if got := RRF(nil, 60, 5); len(got) != 0 {
		t.Fatalf("空输入应为空: %v", got)
	}
}

// TestBestChunkPerDoc 向量腿融合前必须按文档去重：长文档占多块时只能以最佳块的名次投一票，
// 否则累积多票会把真正最相关的单块文档挤出 top1（端到端实测复现）。
func TestBestChunkPerDoc(t *testing.T) {
	// 块级排序（距离升序）：长文档 8 占第 1/3/4 名，单块文档 123 排第 2
	rows := []chunkRow{{DocumentID: 8, Score: 0.51}, {DocumentID: 123, Score: 0.67}, {DocumentID: 8, Score: 0.50}, {DocumentID: 8, Score: 0.49}}
	ids, best := bestChunkPerDoc(rows)
	if len(ids) != 2 || ids[0] != 8 || ids[1] != 123 {
		t.Fatalf("应按首次出现去重且保持名次顺序: %v", ids)
	}
	// 融合结果：单块文档（向量第 2 + 全文第 1）应压过长文档（向量第 1）；不去重时长文档 8 得 3 票反而第一
	merged := RRF([][]uint{ids, {123}}, 60, 5)
	if merged[0] != 123 {
		t.Fatalf("去重后单块文档应排第一: %v", merged)
	}
	// 对照：不去重（旧行为）时长文档靠多块累积票数胜出
	if old := RRF([][]uint{{8, 123, 8, 8}, {123}}, 60, 5); old[0] != 8 {
		t.Fatalf("对照用例应复现旧行为的长文档偏置: %v", old)
	}
	// 最佳块取片段：取分数最高者
	if b := best[8]; b.Score != 0.51 {
		t.Fatalf("应保留最高分块: %+v", b)
	}
}

func TestSnippet(t *testing.T) {
	s := Snippet("标题\n\n"+strings.Repeat("字", maxSnippet+50), "标题")
	if strings.HasPrefix(s, "标题") {
		t.Fatal("应去掉标题前缀行")
	}
	if utf8.RuneCountInString(s) > maxSnippet+3 || !strings.HasSuffix(s, "…") {
		t.Fatalf("应按 rune 截断并加省略号: len=%d", utf8.RuneCountInString(s))
	}
	if got := Snippet("  多个   空白\n换行  ", ""); got != "多个 空白 换行" {
		t.Fatalf("空白应压缩: %q", got)
	}
	// 首行与 heading 不同（无标题的块）：不得误删正文首行
	if got := Snippet("正文首行\n后续", ""); !strings.HasPrefix(got, "正文首行") {
		t.Fatalf("无标题块不应剥首行: %q", got)
	}
}
