package storage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pulse/career-assistant/internal/domain"
)

// SkillQuestion — задача навыка, написанная методистом или черновик от LLM.
type SkillQuestion struct {
	ID         string     `json:"id"`
	Skill      string     `json:"skill"`
	Tier       int        `json:"tier"`
	Topic      string     `json:"topic"`
	Text       string     `json:"text"`
	Options    []string   `json:"options"`
	Answer     int        `json:"answer"`
	Explain    string     `json:"explain"`
	Status     string     `json:"status"`
	Source     string     `json:"source"`
	AuthorID   string     `json:"author_id,omitempty"`
	ReviewerID string     `json:"reviewer_id,omitempty"`
	ReviewNote string     `json:"review_note"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	ReviewedAt *time.Time `json:"reviewed_at,omitempty"`
}

const sqCols = `id, skill, tier, topic, text, options, answer, explain, status, source, coalesce(author_id::text, ''),
	coalesce(reviewer_id::text, ''), review_note, created_at, updated_at, reviewed_at`

func scanSQ(row pgx.Row) (*SkillQuestion, error) {
	var q SkillQuestion
	err := row.Scan(&q.ID, &q.Skill, &q.Tier, &q.Topic, &q.Text, &q.Options, &q.Answer, &q.Explain, &q.Status, &q.Source,
		&q.AuthorID, &q.ReviewerID, &q.ReviewNote, &q.CreatedAt, &q.UpdatedAt, &q.ReviewedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	return &q, nil
}

func (s *Store) AddSkillQuestion(ctx context.Context, q *SkillQuestion) error {
	got, err := scanSQ(s.pool.QueryRow(ctx, `INSERT INTO skill_questions(skill, tier, topic, text, options, answer, explain, source, author_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING `+sqCols,
		q.Skill, q.Tier, q.Topic, q.Text, q.Options, q.Answer, q.Explain, q.Source, nullable(q.AuthorID)))
	if err != nil {
		return err
	}
	*q = *got
	return nil
}

func (s *Store) GetSkillQuestion(ctx context.Context, id string) (*SkillQuestion, error) {
	return scanSQ(s.pool.QueryRow(ctx, `SELECT `+sqCols+` FROM skill_questions WHERE id=$1`, id))
}

// ListSkillQuestions — по статусу и навыку ("" — любые), новые первыми.
func (s *Store) ListSkillQuestions(ctx context.Context, status, skill string, limit int) ([]SkillQuestion, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+sqCols+` FROM skill_questions
		WHERE ($1 = '' OR status = $1) AND ($2 = '' OR skill = $2) ORDER BY created_at DESC LIMIT $3`, status, skill, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SkillQuestion{}
	for rows.Next() {
		q, err := scanSQ(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *q)
	}
	return out, rows.Err()
}

// UpdateSkillQuestionDraft правит черновик; одобренные и отклонённые задачи не правятся.
func (s *Store) UpdateSkillQuestionDraft(ctx context.Context, q *SkillQuestion) error {
	got, err := scanSQ(s.pool.QueryRow(ctx, `UPDATE skill_questions SET tier=$2, topic=$3, text=$4, options=$5, answer=$6, explain=$7,
		updated_at=now() WHERE id=$1 AND status='draft' RETURNING `+sqCols, q.ID, q.Tier, q.Topic, q.Text, q.Options, q.Answer, q.Explain))
	if err == domain.ErrNotFound {
		if _, e := s.GetSkillQuestion(ctx, q.ID); e == nil {
			return domain.ErrConflict
		}
	}
	if err != nil {
		return err
	}
	*q = *got
	return nil
}

// ReviewSkillQuestion переводит задачу из from в to. Конкурентные решения не перетирают друг друга.
func (s *Store) ReviewSkillQuestion(ctx context.Context, id, from, to, reviewerID, note string) (*SkillQuestion, error) {
	q, err := scanSQ(s.pool.QueryRow(ctx, `UPDATE skill_questions SET status=$3, reviewer_id=$4, review_note=$5, reviewed_at=now(), updated_at=now()
		WHERE id=$1 AND status=$2 RETURNING `+sqCols, id, from, to, nullable(reviewerID), note))
	if err == domain.ErrNotFound {
		if _, e := s.GetSkillQuestion(ctx, id); e == nil {
			return nil, domain.ErrConflict
		}
	}
	return q, err
}
