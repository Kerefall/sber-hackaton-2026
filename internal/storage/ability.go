package storage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pulse/career-assistant/internal/ability"
	"github.com/pulse/career-assistant/internal/domain"
)

// UpsertAbilityResults сохраняет попытки (повторный импорт той же выгрузки ничего не дублирует)
// и возвращает, сколько из людей уже связаны со студентами платформы.
func (s *Store) UpsertAbilityResults(ctx context.Context, rs []ability.Result, source string) (linked int, err error) {
	if len(rs) == 0 {
		return 0, nil
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		b := &pgx.Batch{}
		for _, r := range rs {
			var at *time.Time
			if !r.CompletedAt.IsZero() {
				t := r.CompletedAt
				at = &t
			}
			b.Queue(`INSERT INTO ability_results(person_id, test, attempt, score, max_score, percent, completed_at, source)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
				ON CONFLICT (person_id, test, attempt) DO UPDATE SET score=EXCLUDED.score, max_score=EXCLUDED.max_score,
				percent=EXCLUDED.percent, completed_at=EXCLUDED.completed_at, source=EXCLUDED.source, imported_at=now()`,
				r.PersonID, r.Test, r.Attempt, r.Score, r.MaxScore, r.Percent, at, source)
		}
		if err := tx.SendBatch(ctx, b).Close(); err != nil {
			return err
		}
		ids := make([]string, 0, len(rs))
		for _, r := range rs {
			ids = append(ids, r.PersonID)
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM student_profiles WHERE person_id = ANY($1)`, ids).Scan(&linked)
	})
	return linked, mapErr(err)
}

// AbilityResults — все попытки студента (по PersonId из его профиля).
func (s *Store) AbilityResults(ctx context.Context, userID string) ([]ability.Result, error) {
	rows, err := s.pool.Query(ctx, `SELECT a.person_id, a.test, a.attempt, a.score, a.max_score, a.percent, a.completed_at
		FROM ability_results a JOIN student_profiles p ON p.person_id = a.person_id
		WHERE p.user_id = $1 ORDER BY a.test, a.attempt`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []ability.Result
	for rows.Next() {
		var r ability.Result
		var at *time.Time
		if err := rows.Scan(&r.PersonID, &r.Test, &r.Attempt, &r.Score, &r.MaxScore, &r.Percent, &at); err != nil {
			return nil, err
		}
		if at != nil {
			r.CompletedAt = *at
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// PersonID — связанный с профилем PersonId платформы ("" — не связан).
func (s *Store) PersonID(ctx context.Context, userID string) (string, error) {
	var id *string
	err := s.pool.QueryRow(ctx, `SELECT person_id FROM student_profiles WHERE user_id=$1`, userID).Scan(&id)
	if err != nil {
		return "", mapErr(err)
	}
	return deref(id), nil
}

// SetPersonID связывает студента с PersonId платформы; пустая строка снимает связь.
// Один PersonId — один студент: попытка связать занятый вернёт ErrConflict.
func (s *Store) SetPersonID(ctx context.Context, userID, personID string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE student_profiles SET person_id=$2 WHERE user_id=$1`, userID, nullable(personID))
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}
