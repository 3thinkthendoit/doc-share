package rag

import (
	"context"
	"errors"
	"log"
	"strings"
	"unicode/utf8"

	"doc-share/internal/search"

	"github.com/pgvector/pgvector-go"
)

// errNotConfigured 默认 LLM 配置缺少 embedding_model / base_url。
var errNotConfigured = errors.New("rag: 未配置 embedding（默认 LLM 配置的 embedding_model 为空）")

// ErrNotReady 索引尚未完成首轮同步（或上游持续失败），调用方应回退普通搜索。
var ErrNotReady = errors.New("rag: 向量索引未就绪")

// rrfK 倒数排名融合平滑常数（文献常用 60）
const rrfK = 60

// maxSnippet 片段最大字符数（按 rune）
const maxSnippet = 600

// Hit 一条召回结果：文档 ID + 标题/版本 + 最相关片段。已按调用方的权限范围过滤。
type Hit struct {
	DocumentID uint
	Title      string
	Version    string
	ChunkIndex int
	Heading    string
	Snippet    string
}

// chunkRow 向量腿 / 补取查询结果
type chunkRow struct {
	DocumentID uint
	ChunkIndex int
	Heading    string
	Content    string
	Score      float32
}

// Retrieve 混合召回：向量 topK（doc_chunks 余弦距离）+ PG 全文 topK（search.Service.FTSIDs）→ RRF 融合。
// 每篇文档只保留一个最相关片段；全文腿独有命中的文档取其首块作片段。
// 返回顺序即相关度顺序；未就绪 / 未配置返回 ErrNotReady / errNotConfigured，调用方回退普通搜索。
func (s *Syncer) Retrieve(ctx context.Context, p search.Params, topK int) ([]Hit, error) {
	if !s.Ready() {
		return nil, ErrNotReady
	}
	// 无 search.Service 就没有权限范围，宁可不召回也不能泄露不可见文档
	if s.search == nil {
		return nil, errors.New("rag: 未注入 search.Service，无法做权限过滤")
	}
	if topK <= 0 {
		topK = 5
	}
	model := s.emb.Model()
	if model == "" {
		return nil, errNotConfigured
	}
	qvec, err := s.emb.Embed(ctx, []string{p.Query})
	if err != nil {
		return nil, err
	}
	if len(qvec) != 1 || len(qvec[0]) != s.curDim || s.curDim == 0 {
		return nil, errors.New("查询向量维度与索引不一致（等待下一轮校正）")
	}
	q := pgvector.NewVector(qvec[0]).String()

	// 每路多取一倍候选，给 RRF 融合留出重叠空间
	cand := topK * 2
	if cand < 10 {
		cand = 10
	}
	// 块级候选放大：长文档在 top-N 里占多块，按文档去重后仍需接近 cand 篇文档参与融合
	chunkCand := cand * 4
	var vrows []chunkRow
	if err := s.db.Raw(`SELECT document_id, chunk_index, heading, content, 1 - (embedding <=> ?::vector) AS score
		FROM doc_chunks WHERE embedding_model = ? AND dim = ?
		ORDER BY embedding <=> ?::vector LIMIT ?`, q, model, s.curDim, q, chunkCand).Scan(&vrows).Error; err != nil {
		return nil, err
	}
	vecIDs, best := bestChunkPerDoc(vrows)
	if len(vecIDs) > cand { // 两路名次深度一致，避免深名次的微弱票数压过另一路前排
		vecIDs = vecIDs[:cand]
	}
	var ftsIDs []uint
	if s.search != nil {
		if ids, err := s.search.FTSIDs(p, cand); err != nil {
			log.Printf("[rag] 全文腿失败，仅用向量腿: %v", err)
		} else {
			ftsIDs = ids
		}
	}
	if len(vecIDs) == 0 && len(ftsIDs) == 0 {
		return nil, nil
	}
	merged := RRF([][]uint{vecIDs, ftsIDs}, rrfK, topK)
	if len(merged) == 0 {
		return nil, nil
	}

	// 权限兜底：向量腿直接查 doc_chunks 不带权限，这里统一经 ScopeQuery 回表过滤，
	// 同时取标题 / 版本供调用方直接渲染，不再需要二次查询。不可见的文档直接剔除。
	var docs []struct {
		ID      uint
		Title   string
		Version string
	}
	if err := s.search.ScopeQuery(p).Select("id, title, version").Where("id IN ?", merged).
		Find(&docs).Error; err != nil {
		return nil, err
	}
	meta := make(map[uint]int, len(docs))
	for i := range docs {
		meta[docs[i].ID] = i
	}
	visible := merged[:0]
	for _, id := range merged {
		if _, ok := meta[id]; ok {
			visible = append(visible, id)
		}
	}
	merged = visible
	if len(merged) == 0 {
		return nil, nil
	}

	// 全文腿独有命中的文档：补取其首块作片段
	var missing []uint
	for _, id := range merged {
		if _, ok := best[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		var rows []chunkRow
		if err := s.db.Raw(`SELECT DISTINCT ON (document_id) document_id, chunk_index, heading, content, 0 AS score
			FROM doc_chunks WHERE document_id IN ? ORDER BY document_id, chunk_index`, missing).Scan(&rows).Error; err != nil {
			log.Printf("[rag] 补取片段失败: %v", err)
		}
		for _, r := range rows {
			best[r.DocumentID] = r
		}
	}

	hits := make([]Hit, 0, len(merged))
	for _, id := range merged {
		r, ok := best[id]
		h := Hit{DocumentID: id, Title: docs[meta[id]].Title, Version: docs[meta[id]].Version}
		if !ok {
			hits = append(hits, h) // 向量尚未就绪的竞态：仍返回文档但无片段
			continue
		}
		h.ChunkIndex, h.Heading, h.Snippet = r.ChunkIndex, r.Heading, Snippet(r.Content, r.Heading)
		hits = append(hits, h)
	}
	return hits, nil
}

// bestChunkPerDoc 把按距离升序的块级候选按文档去重：每篇只保留最相关块，并以该块的名次参与 RRF 融合。
// 不去重时长文档在候选里占多块会累积多票，把真正最相关的单块文档挤出前排。
// 第二个返回值为每篇文档的最佳块（取片段用），入参顺序即距离升序，首次出现即最佳块。
func bestChunkPerDoc(rows []chunkRow) ([]uint, map[uint]chunkRow) {
	ids := make([]uint, 0, len(rows))
	best := make(map[uint]chunkRow, len(rows))
	for _, r := range rows {
		if b, ok := best[r.DocumentID]; ok {
			if r.Score > b.Score {
				best[r.DocumentID] = r
			}
			continue
		}
		best[r.DocumentID] = r
		ids = append(ids, r.DocumentID)
	}
	return ids, best
}

// Snippet 去掉拼入的标题前缀行、压缩空白并按 rune 截断，用于给 LLM 的上下文。
// heading 为该块所属标题路径；仅当首行与之完全一致时才剥掉，避免误删正文首行。
func Snippet(text, heading string) string {
	text = strings.TrimSpace(text)
	if heading != "" && strings.HasPrefix(text, heading+"\n") {
		text = strings.TrimSpace(text[len(heading)+1:])
	}
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) > maxSnippet {
		text = string([]rune(text)[:maxSnippet]) + "…"
	}
	return text
}
