package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/pulse/career-assistant/internal/domain"
)

type ExperimentVariant struct {
	Key          string  `json:"key"`
	Weight       float64 `json:"weight"`
	Instructions string  `json:"instructions"`
}

type Experiment struct {
	ID          string              `json:"id"`
	Purpose     string              `json:"purpose"`
	Description string              `json:"description"`
	Variants    []ExperimentVariant `json:"variants"`
	Status      string              `json:"status"`
	Winner      string              `json:"winner,omitempty"`
	CreatedAt   time.Time           `json:"created_at"`
	StartedAt   *time.Time          `json:"started_at,omitempty"`
	StoppedAt   *time.Time          `json:"stopped_at,omitempty"`
}

const expCols = `id, purpose, description, variants, status, winner, created_at, started_at, stopped_at`

func scanExperiment(row pgx.Row) (*Experiment, error) {
	var e Experiment
	var raw []byte
	if err := row.Scan(&e.ID, &e.Purpose, &e.Description, &raw, &e.Status, &e.Winner, &e.CreatedAt, &e.StartedAt, &e.StoppedAt); err != nil {
		return nil, mapErr(err)
	}
	if err := json.Unmarshal(raw, &e.Variants); err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *Store) CreateExperiment(ctx context.Context, e *Experiment, by string) error {
	v, _ := json.Marshal(e.Variants)
	err := s.pool.QueryRow(ctx, `INSERT INTO prompt_experiments(id, purpose, description, variants, created_by) VALUES ($1,$2,$3,$4,$5)
		RETURNING `+expCols, e.ID, e.Purpose, e.Description, v, nullable(by)).Scan(&e.ID, &e.Purpose, &e.Description, new([]byte), &e.Status, &e.Winner, &e.CreatedAt, &e.StartedAt, &e.StoppedAt)
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return fmt.Errorf("%w: эксперимент %q уже есть", domain.ErrConflict, e.ID)
	}
	return mapErr(err)
}

func (s *Store) GetExperiment(ctx context.Context, id string) (*Experiment, error) {
	return scanExperiment(s.pool.QueryRow(ctx, `SELECT `+expCols+` FROM prompt_experiments WHERE id = $1`, id))
}

func (s *Store) ListExperiments(ctx context.Context, status string) ([]Experiment, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+expCols+` FROM prompt_experiments WHERE ($1 = '' OR status = $1) ORDER BY created_at DESC`, status)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []Experiment{}
	for rows.Next() {
		e, err := scanExperiment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

// StartExperiment запускает черновик; второй запущенный эксперимент для той же задачи — конфликт.
func (s *Store) StartExperiment(ctx context.Context, id string) (*Experiment, error) {
	e, err := scanExperiment(s.pool.QueryRow(ctx, `UPDATE prompt_experiments SET status = 'running', started_at = now()
		WHERE id = $1 AND status = 'draft' RETURNING `+expCols, id))
	var pe *pgconn.PgError
	switch {
	case errors.As(err, &pe) && pe.Code == "23505":
		return nil, fmt.Errorf("%w: для этой задачи уже идёт другой эксперимент — сначала остановите его", domain.ErrConflict)
	case errors.Is(err, domain.ErrNotFound):
		if _, gerr := s.GetExperiment(ctx, id); gerr == nil {
			return nil, fmt.Errorf("%w: запустить можно только черновик", domain.ErrConflict)
		}
	}
	return e, err
}

func (s *Store) StopExperiment(ctx context.Context, id, winner string) (*Experiment, error) {
	e, err := scanExperiment(s.pool.QueryRow(ctx, `UPDATE prompt_experiments SET status = 'stopped', stopped_at = now(), winner = $2
		WHERE id = $1 AND status = 'running' RETURNING `+expCols, id, winner))
	if errors.Is(err, domain.ErrNotFound) {
		if _, gerr := s.GetExperiment(ctx, id); gerr == nil {
			return nil, fmt.Errorf("%w: остановить можно только запущенный эксперимент", domain.ErrConflict)
		}
	}
	return e, err
}

func (s *Store) AddExposures(ctx context.Context, expID, variant, userID, refKind string, refIDs []string, byLLM bool) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO experiment_exposures(experiment_id, variant, user_id, ref_kind, ref_id, by_llm)
		SELECT $1, $2, $3, $4, unnest($5::uuid[]), $6`, expID, variant, nullable(userID), refKind, refIDs, byLLM)
	return mapErr(err)
}

// VariantStats — сырые показатели варианта.
type VariantStats struct {
	Variant   string
	Users     int
	Exposures int
	ByLLM     int
	Likes     int // оценки ответов / траекторий
	Dislikes  int
	Continued int // ответ, после которого студент продолжил беседу (для чата)
	Accepted  int // принятые траектории (для планов)
	AvgChars  float64
}

func (s *Store) ExperimentStats(ctx context.Context, expID string) ([]VariantStats, error) {
	rows, err := s.pool.Query(ctx, `
WITH ex AS (SELECT * FROM experiment_exposures WHERE experiment_id = $1),
fb AS (SELECT DISTINCT ON (f.user_id, f.target_id) f.target_id, f.rating FROM feedback f
        WHERE f.target_type IN ('message', 'trajectory') AND f.target_id IN (SELECT ref_id::text FROM ex)
        ORDER BY f.user_id, f.target_id, f.created_at DESC)
SELECT ex.variant, count(DISTINCT ex.user_id), count(*), count(*) FILTER (WHERE ex.by_llm),
  count(*) FILTER (WHERE fb.rating IN (1, 4, 5)), count(*) FILTER (WHERE fb.rating IN (-1, 2)),
  count(*) FILTER (WHERE ex.ref_kind = 'message' AND EXISTS (
     SELECT 1 FROM chat_messages m JOIN chat_messages nx ON nx.session_id = m.session_id
      WHERE m.id = ex.ref_id AND nx.role = 'user' AND nx.created_at > m.created_at)),
  count(*) FILTER (WHERE ex.ref_kind = 'trajectory' AND EXISTS (
     SELECT 1 FROM trajectories t WHERE t.id = ex.ref_id AND (t.started_at IS NOT NULL OR t.status IN ('active', 'completed')))),
  coalesce(avg(length(m.content)) FILTER (WHERE ex.ref_kind = 'message'), 0)
FROM ex LEFT JOIN fb ON fb.target_id = ex.ref_id::text LEFT JOIN chat_messages m ON m.id = ex.ref_id
GROUP BY ex.variant`, expID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []VariantStats
	for rows.Next() {
		var v VariantStats
		if err := rows.Scan(&v.Variant, &v.Users, &v.Exposures, &v.ByLLM, &v.Likes, &v.Dislikes, &v.Continued, &v.Accepted, &v.AvgChars); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
