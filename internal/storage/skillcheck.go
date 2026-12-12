package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pulse/career-assistant/internal/domain"
)

const skillCheckCols = `id, user_id, skill, items, answers, correct, total, level, status, started_at, expires_at, finished_at`

func scanSkillCheck(row interface{ Scan(...any) error }) (*domain.SkillCheckAttempt, error) {
	var a domain.SkillCheckAttempt
	var lvl *float32
	if err := row.Scan(&a.ID, &a.UserID, &a.Skill, &a.Items, &a.Answers, &a.Correct, &a.Total, &lvl, &a.Status,
		&a.StartedAt, &a.ExpiresAt, &a.FinishedAt); err != nil {
		return nil, mapErr(err)
	}
	if lvl != nil {
		v := float64(*lvl)
		a.Level = &v
	}
	return &a, nil
}

// StartSkillCheck начинает попытку. Если по навыку есть незавершённая и не истёкшая попытка,
// возвращает её (повторное нажатие «Начать» не сжигает попытки). Не больше maxPerDay попыток
// по навыку за сутки: иначе задачи можно было бы перебрать.
func (s *Store) StartSkillCheck(ctx context.Context, userID, skill string, items any, ttl time.Duration, maxPerDay int) (*domain.SkillCheckAttempt, bool, error) {
	var out *domain.SkillCheckAttempt
	created := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// одновременные «Начать» одного студента по одному навыку выстраиваются в очередь
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "skillcheck:"+userID+":"+skill); err != nil {
			return err
		}
		cur, err := scanSkillCheck(tx.QueryRow(ctx, `SELECT `+skillCheckCols+` FROM skill_check_attempts
			WHERE user_id=$1 AND skill=$2 AND status='started' AND expires_at > now() ORDER BY started_at DESC LIMIT 1`, userID, skill))
		if err == nil {
			out = cur
			return nil
		}
		if err != domain.ErrNotFound {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM skill_check_attempts WHERE user_id=$1 AND skill=$2
			AND started_at > now() - interval '24 hours'`, userID, skill).Scan(&n); err != nil {
			return err
		}
		if n >= maxPerDay {
			return fmt.Errorf("%w: по этому навыку уже %d попытки за сутки — следующая будет доступна завтра", domain.ErrRateLimited, n)
		}
		raw, err := json.Marshal(items)
		if err != nil {
			return err
		}
		out, err = scanSkillCheck(tx.QueryRow(ctx, `INSERT INTO skill_check_attempts(user_id, skill, items, expires_at)
			VALUES ($1,$2,$3, now() + make_interval(secs => $4)) RETURNING `+skillCheckCols, userID, skill, raw, ttl.Seconds()))
		created = err == nil
		return err
	})
	return out, created, err
}

func (s *Store) GetSkillCheck(ctx context.Context, id string) (*domain.SkillCheckAttempt, error) {
	return scanSkillCheck(s.pool.QueryRow(ctx, `SELECT `+skillCheckCols+` FROM skill_check_attempts WHERE id=$1`, id))
}

// FinishSkillCheck атомарно закрывает попытку и применяет результат к профилю (fn).
// Повторная отправка или отправка после истечения времени отклоняется (ErrConflict).
func (s *Store) FinishSkillCheck(ctx context.Context, id, userID string, answers any, correct, total int, level float64,
	fn func(*domain.StudentProfile) error) (*domain.StudentProfile, error) {
	raw, err := json.Marshal(answers)
	if err != nil {
		return nil, err
	}
	var out *domain.StudentProfile
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var status string
		var expired bool
		err := tx.QueryRow(ctx, `SELECT status, expires_at < now() FROM skill_check_attempts WHERE id=$1 AND user_id=$2 FOR UPDATE`,
			id, userID).Scan(&status, &expired)
		if err != nil {
			return mapErr(err)
		}
		if status != "started" {
			return fmt.Errorf("%w: ответы на эту попытку уже отправлены", domain.ErrConflict)
		}
		if expired {
			return fmt.Errorf("%w: время на попытку истекло — начни новую", domain.ErrConflict)
		}
		if _, err := tx.Exec(ctx, `UPDATE skill_check_attempts SET status='finished', answers=$2, correct=$3, total=$4, level=$5,
			finished_at=now() WHERE id=$1`, id, raw, correct, total, level); err != nil {
			return mapErr(err)
		}
		p, err := getProfile(ctx, tx, userID, " FOR UPDATE")
		if err != nil {
			return err
		}
		if err := fn(p); err != nil {
			return err
		}
		if err := saveProfile(ctx, tx, p); err != nil {
			return err
		}
		out = p
		return nil
	})
	return out, err
}

// SkillCheckStat — сводка по навыку: последний результат и попытки за сутки.
type SkillCheckStat struct {
	Skill        string
	LastLevel    *float64
	LastFinished *time.Time
	AttemptsDay  int
	OpenID       string // незавершённая попытка, если есть
}

func (s *Store) SkillCheckStats(ctx context.Context, userID string) (map[string]SkillCheckStat, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT skill,
			(SELECT level FROM skill_check_attempts b WHERE b.user_id=a.user_id AND b.skill=a.skill AND b.status='finished'
				ORDER BY finished_at DESC LIMIT 1),
			max(finished_at),
			count(*) FILTER (WHERE started_at > now() - interval '24 hours'),
			coalesce((SELECT id::text FROM skill_check_attempts c WHERE c.user_id=a.user_id AND c.skill=a.skill
				AND c.status='started' AND c.expires_at > now() ORDER BY started_at DESC LIMIT 1), '')
		FROM skill_check_attempts a WHERE user_id=$1 GROUP BY user_id, skill`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]SkillCheckStat{}
	for rows.Next() {
		var st SkillCheckStat
		var lvl *float32
		if err := rows.Scan(&st.Skill, &lvl, &st.LastFinished, &st.AttemptsDay, &st.OpenID); err != nil {
			return nil, err
		}
		if lvl != nil {
			v := float64(*lvl)
			st.LastLevel = &v
		}
		out[st.Skill] = st
	}
	return out, rows.Err()
}
