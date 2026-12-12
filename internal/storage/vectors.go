package storage

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"

	"github.com/pulse/career-assistant/internal/semantic"
)

// PGVectors — векторное хранилище на pgvector. Колонка без фиксированной размерности,
// поэтому в одной таблице живут векторы разных моделей; для каждой размерности
// создаётся частичный HNSW-индекс по выражению embedding::vector(N).
type PGVectors struct {
	s       *Store
	indexed sync.Map // dim -> struct{}
}

// EnableVectors подключает расширение pgvector и создаёт таблицу эмбеддингов.
// Возвращает ошибку, если расширение недоступно (тогда сервис использует хранилище в памяти).
func (s *Store) EnableVectors(ctx context.Context) (*PGVectors, error) {
	if _, err := s.pool.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS vector`); err != nil {
		return nil, fmt.Errorf("pgvector недоступен: %w", err)
	}
	_, err := s.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS catalog_embeddings (
		model        TEXT NOT NULL,
		kind         TEXT NOT NULL,
		item_id      TEXT NOT NULL,
		dim          INT  NOT NULL,
		content_hash TEXT NOT NULL,
		embedding    vector NOT NULL,
		updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
		PRIMARY KEY (model, kind, item_id))`)
	if err != nil {
		return nil, err
	}
	return &PGVectors{s: s}, nil
}

func (v *PGVectors) Backend() string { return "pgvector" }

func (v *PGVectors) Hashes(ctx context.Context, model string) (map[semantic.Key]string, error) {
	rows, err := v.s.pool.Query(ctx, `SELECT kind, item_id, content_hash FROM catalog_embeddings WHERE model=$1`, model)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[semantic.Key]string{}
	for rows.Next() {
		var k semantic.Key
		var h string
		if err := rows.Scan(&k.Kind, &k.ID, &h); err != nil {
			return nil, err
		}
		out[k] = h
	}
	return out, rows.Err()
}

func (v *PGVectors) Upsert(ctx context.Context, model string, items []semantic.Item) error {
	if len(items) == 0 {
		return nil
	}
	batch := &pgx.Batch{}
	for _, it := range items {
		batch.Queue(`INSERT INTO catalog_embeddings (model, kind, item_id, dim, content_hash, embedding)
			VALUES ($1,$2,$3,$4,$5,$6::vector)
			ON CONFLICT (model, kind, item_id) DO UPDATE
			SET dim=EXCLUDED.dim, content_hash=EXCLUDED.content_hash, embedding=EXCLUDED.embedding, updated_at=now()`,
			model, it.Kind, it.ID, len(it.Vector), it.Hash, vecLiteral(it.Vector))
	}
	if err := v.s.pool.SendBatch(ctx, batch).Close(); err != nil {
		return err
	}
	return v.ensureIndex(ctx, len(items[0].Vector))
}

// ensureIndex создаёт HNSW-индекс для размерности (pgvector индексирует vector до 2000 измерений;
// для больших — точный перебор, которого для каталога достаточно).
func (v *PGVectors) ensureIndex(ctx context.Context, dim int) error {
	if dim <= 0 || dim > 2000 {
		return nil
	}
	if _, ok := v.indexed.Load(dim); ok {
		return nil
	}
	q := fmt.Sprintf(`CREATE INDEX IF NOT EXISTS catalog_embeddings_hnsw_%d ON catalog_embeddings
		USING hnsw ((embedding::vector(%d)) vector_cosine_ops) WHERE dim = %d`, dim, dim, dim)
	if _, err := v.s.pool.Exec(ctx, q); err != nil {
		return fmt.Errorf("hnsw index: %w", err)
	}
	v.indexed.Store(dim, struct{}{})
	return nil
}

func (v *PGVectors) Delete(ctx context.Context, model string, keys []semantic.Key) error {
	batch := &pgx.Batch{}
	for _, k := range keys {
		batch.Queue(`DELETE FROM catalog_embeddings WHERE model=$1 AND kind=$2 AND item_id=$3`, model, k.Kind, k.ID)
	}
	return v.s.pool.SendBatch(ctx, batch).Close()
}

func (v *PGVectors) Search(ctx context.Context, model string, vec []float32, kinds []string, limit int) ([]semantic.Hit, error) {
	dim := len(vec)
	if dim == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 10
	}
	var hits []semantic.Hit
	err := pgx.BeginFunc(ctx, v.s.pool, func(tx pgx.Tx) error {
		// HNSW отбирает ef_search кандидатов до фильтра по виду — берём с запасом
		if _, err := tx.Exec(ctx, fmt.Sprintf(`SET LOCAL hnsw.ef_search = %d`, min(max(limit*4, 100), 1000))); err != nil {
			return err
		}
		q := fmt.Sprintf(`SELECT kind, item_id, 1 - (embedding::vector(%[1]d) <=> $2::vector(%[1]d)) AS score
			FROM catalog_embeddings
			WHERE model=$1 AND dim=%[1]d AND ($3::text[] IS NULL OR kind = ANY($3))
			ORDER BY embedding::vector(%[1]d) <=> $2::vector(%[1]d)
			LIMIT $4`, dim)
		var kindArg any
		if len(kinds) > 0 {
			kindArg = kinds
		}
		rows, err := tx.Query(ctx, q, model, vecLiteral(vec), kindArg, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var h semantic.Hit
			if err := rows.Scan(&h.Kind, &h.ID, &h.Score); err != nil {
				return err
			}
			hits = append(hits, h)
		}
		return rows.Err()
	})
	return hits, err
}

func (v *PGVectors) Get(ctx context.Context, model string, key semantic.Key) ([]float32, error) {
	var lit string
	err := v.s.pool.QueryRow(ctx, `SELECT embedding::text FROM catalog_embeddings WHERE model=$1 AND kind=$2 AND item_id=$3`,
		model, key.Kind, key.ID).Scan(&lit)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseVec(lit)
}

func vecLiteral(v []float32) string {
	var b strings.Builder
	b.Grow(len(v) * 10)
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(x), 'g', 7, 32))
	}
	b.WriteByte(']')
	return b.String()
}

func parseVec(s string) ([]float32, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(strings.TrimSuffix(s, "]"), "[")
	if s == "" {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	out := make([]float32, len(parts))
	for i, p := range parts {
		f, err := strconv.ParseFloat(strings.TrimSpace(p), 32)
		if err != nil {
			return nil, fmt.Errorf("vector parse: %w", err)
		}
		out[i] = float32(f)
	}
	return out, nil
}

func (v *PGVectors) Prune(ctx context.Context, keepModel string) (int, error) {
	tag, err := v.s.pool.Exec(ctx, `DELETE FROM catalog_embeddings WHERE model <> $1`, keepModel)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}
