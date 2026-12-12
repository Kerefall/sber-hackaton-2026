package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pulse/career-assistant/internal/domain"
)

// Interview — попытка тренажёра собеседования.
type Interview struct {
	ID         string          `json:"id"`
	UserID     string          `json:"-"`
	RoleID     string          `json:"role_id,omitempty"`
	RoleTitle  string          `json:"role_title"`
	Questions  json.RawMessage `json:"-"`
	Answers    json.RawMessage `json:"-"`
	Status     string          `json:"status"`
	Summary    json.RawMessage `json:"-"`
	CreatedAt  time.Time       `json:"created_at"`
	FinishedAt *time.Time      `json:"finished_at,omitempty"`
}

const interviewCols = `id, user_id, coalesce(role_id::text, ''), role_title, questions, answers, status, summary, created_at, finished_at`

func scanInterview(row pgx.Row) (*Interview, error) {
	var iv Interview
	var summary []byte
	if err := row.Scan(&iv.ID, &iv.UserID, &iv.RoleID, &iv.RoleTitle, &iv.Questions, &iv.Answers, &iv.Status, &summary, &iv.CreatedAt, &iv.FinishedAt); err != nil {
		return nil, mapErr(err)
	}
	iv.Summary = summary
	return &iv, nil
}

// CreateInterview начинает собеседование; не больше maxPerDay в сутки на студента.
func (s *Store) CreateInterview(ctx context.Context, userID, roleID, roleTitle string, questions any, maxPerDay int) (*Interview, error) {
	q, err := json.Marshal(questions)
	if err != nil {
		return nil, err
	}
	var out *Interview
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('interview:' || $1, 0))`, userID); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM interviews WHERE user_id = $1 AND created_at > now() - interval '1 day'`, userID).Scan(&n); err != nil {
			return err
		}
		if n >= maxPerDay {
			return fmt.Errorf("%w: за сутки можно пройти %d тренировочных собеседований — следующее будет доступно завтра", domain.ErrRateLimited, maxPerDay)
		}
		iv, err := scanInterview(tx.QueryRow(ctx, `INSERT INTO interviews(user_id, role_id, role_title, questions) VALUES ($1, $2, $3, $4)
			RETURNING `+interviewCols, userID, nullable(roleID), roleTitle, q))
		out = iv
		return err
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

func (s *Store) GetInterview(ctx context.Context, id string) (*Interview, error) {
	return scanInterview(s.pool.QueryRow(ctx, `SELECT `+interviewCols+` FROM interviews WHERE id = $1`, id))
}

func (s *Store) ListInterviews(ctx context.Context, userID string) ([]Interview, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+interviewCols+` FROM interviews WHERE user_id = $1 ORDER BY created_at DESC LIMIT 50`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []Interview
	for rows.Next() {
		iv, err := scanInterview(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *iv)
	}
	return out, rows.Err()
}

// SaveInterviewAnswer записывает ответ на вопрос n (повторный ответ заменяет прежний).
// fn получает собеседование после записи (под блокировкой строки) и может вернуть итог —
// тогда собеседование завершается.
func (s *Store) SaveInterviewAnswer(ctx context.Context, id, userID string, n int, answer any,
	fn func(iv *Interview) (summary any, err error)) (*Interview, error) {
	a, err := json.Marshal(answer)
	if err != nil {
		return nil, err
	}
	var out *Interview
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		iv, err := scanInterview(tx.QueryRow(ctx, `SELECT `+interviewCols+` FROM interviews WHERE id = $1 FOR UPDATE`, id))
		if err != nil {
			return err
		}
		if iv.UserID != userID {
			return domain.ErrNotFound
		}
		if iv.Status == "finished" {
			return fmt.Errorf("%w: собеседование уже завершено — начните новое", domain.ErrConflict)
		}
		iv, err = scanInterview(tx.QueryRow(ctx, `UPDATE interviews SET answers = jsonb_set(answers, ARRAY[$2], $3::jsonb)
			WHERE id = $1 RETURNING `+interviewCols, id, strconv.Itoa(n), a))
		if err != nil {
			return err
		}
		summary, err := fn(iv)
		if err != nil {
			return err
		}
		if summary != nil {
			sj, err := json.Marshal(summary)
			if err != nil {
				return err
			}
			iv, err = scanInterview(tx.QueryRow(ctx, `UPDATE interviews SET status = 'finished', summary = $2, finished_at = now()
				WHERE id = $1 RETURNING `+interviewCols, id, sj))
			if err != nil {
				return err
			}
		}
		out = iv
		return nil
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}
