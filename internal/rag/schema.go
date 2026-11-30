package rag

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// PG 专有 DDL：doc_chunks 表与 embedding 列不进 AutoMigrate（MySQL / SQLite 没有 vector 类型）。
// 全部幂等；仅 PostgreSQL 调用。

// ensureChunksTable 建表。embedding 列先建为无维度 vector，拿到实际维度后再由 ensureEmbeddingDim 定型。
func ensureChunksTable(db *gorm.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS doc_chunks (
			id              bigserial PRIMARY KEY,
			document_id     bigint       NOT NULL,
			chunk_index     integer      NOT NULL,
			heading         text         NOT NULL DEFAULT '',
			content         text         NOT NULL,
			content_version bigint       NOT NULL DEFAULT 0,
			embedding_model varchar(128) NOT NULL DEFAULT '',
			dim             integer      NOT NULL DEFAULT 0,
			embedding       vector
		)`,
		`CREATE INDEX IF NOT EXISTS idx_doc_chunks_document ON doc_chunks (document_id)`,
		// 增量水位：按 (document_id, content_version) 判陈旧
		`CREATE INDEX IF NOT EXISTS idx_doc_chunks_doc_version ON doc_chunks (document_id, content_version)`,
	}
	for _, s := range stmts {
		if err := db.Exec(s).Error; err != nil {
			return fmt.Errorf("%s: %w", firstWords(s), err)
		}
	}
	return nil
}

// ensureEmbeddingDim 把 embedding 列定型为 vector(dim)（HNSW 索引要求固定维度）并建余弦距离 HNSW 索引。
// 维度变化时先清空旧向量（不同维度无法共存），由随后的全量同步重建。
func ensureEmbeddingDim(db *gorm.DB, dim int) (cleared bool, err error) {
	var typ string
	if err := db.Raw(`SELECT format_type(atttypid, atttypmod) FROM pg_attribute
		WHERE attrelid = 'doc_chunks'::regclass AND attname = 'embedding' AND NOT attisdropped`).Scan(&typ).Error; err != nil {
		return false, err
	}
	if typ != fmt.Sprintf("vector(%d)", dim) {
		if err := db.Exec("DELETE FROM doc_chunks").Error; err != nil {
			return false, err
		}
		if err := db.Exec(fmt.Sprintf("ALTER TABLE doc_chunks ALTER COLUMN embedding TYPE vector(%d)", dim)).Error; err != nil {
			return false, err
		}
		cleared = true
	}
	// CONCURRENTLY 不锁写；要求自动提交（db.Exec 不在事务内）
	err = db.Exec(`CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_doc_chunks_embedding_hnsw
		ON doc_chunks USING hnsw (embedding vector_cosine_ops)`).Error
	return cleared, err
}

// dropChunks 删除某文档的全部块（硬删 / 软删 / 类型不再是 markdown 时调用）。
func dropChunks(db *gorm.DB, docID uint) error {
	return db.Exec("DELETE FROM doc_chunks WHERE document_id = ?", docID).Error
}

// insertChunk 插入一个块。embedding 以文本形式（"[0.1,0.2,...]"）传入并显式转成 vector。
func insertChunk(db *gorm.DB, c Chunk, docID uint, version int64, model string, dim int, vec string) error {
	return db.Exec(`INSERT INTO doc_chunks
		(document_id, chunk_index, heading, content, content_version, embedding_model, dim, embedding)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?::vector)`,
		docID, c.Index, c.Heading, c.Text, version, model, dim, vec).Error
}

// vectorConfigs 表中已存在的 (embedding_model, dim) 组合，用于检测模型 / 维度切换。
func vectorConfigs(db *gorm.DB) (map[[2]any]bool, error) {
	var rows []struct {
		EmbeddingModel string
		Dim            int
	}
	if err := db.Raw(`SELECT DISTINCT embedding_model, dim FROM doc_chunks`).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := map[[2]any]bool{}
	for _, r := range rows {
		out[[2]any{r.EmbeddingModel, r.Dim}] = true
	}
	return out, nil
}

// staleDocIDs 返回需要（重新）向量化的 markdown 文档 ID：没有与当前 content_version 对应的块。
// afterID 为游标（只取 id > afterID），保证失败文档不会让同一次扫描反复命中；
// since 非零时只看 updated_at > since（增量），零值即全量。
func staleDocIDs(db *gorm.DB, since any, afterID uint, limit int) ([]uint, error) {
	var ids []uint
	q := db.Raw(`SELECT d.id FROM documents d
		WHERE d.type = 'markdown' AND d.deleted_at IS NULL AND d.id > ?
		  AND NOT EXISTS (SELECT 1 FROM doc_chunks c WHERE c.document_id = d.id AND c.content_version = d.content_version)
		  AND (?::timestamptz IS NULL OR d.updated_at > ?::timestamptz)
		ORDER BY d.id LIMIT ?`, afterID, since, since, limit)
	if err := q.Scan(&ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

// countStale 与 staleDocIDs 同口径的总数（不含游标）。
func countStale(db *gorm.DB, model string, dim int) (int64, error) {
	var n int64
	err := db.Raw(`SELECT COUNT(*) FROM documents d
		WHERE d.type = 'markdown' AND d.deleted_at IS NULL
		  AND NOT EXISTS (SELECT 1 FROM doc_chunks c WHERE c.document_id = d.id
		                  AND c.content_version = d.content_version
		                  AND c.embedding_model = ? AND c.dim = ?)`, model, dim).Scan(&n).Error
	return n, err
}

func firstWords(s string) string {
	f := strings.Fields(s)
	if len(f) > 3 {
		f = f[:3]
	}
	return strings.Join(f, " ")
}
