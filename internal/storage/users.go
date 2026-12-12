package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/pulse/career-assistant/internal/domain"
)

func (s *Store) CreateUser(ctx context.Context, u *domain.User) error {
	// пользователь и пустой профиль создаются вместе: без профиля пользователь не сможет работать
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`INSERT INTO users(email, password_hash, full_name, role) VALUES ($1,$2,$3,$4) RETURNING id, created_at`,
			u.Email, u.PasswordHash, u.FullName, u.Role).Scan(&u.ID, &u.CreatedAt)
		if err != nil {
			return mapErr(err)
		}
		_, err = tx.Exec(ctx, `INSERT INTO student_profiles(user_id) VALUES ($1) ON CONFLICT DO NOTHING`, u.ID)
		return mapErr(err)
	})
}

const userCols = `id, email, password_hash, full_name, role, created_at`

func scanUser(row interface{ Scan(...any) error }) (*domain.User, error) {
	var u domain.User
	if err := row.Scan(&u.ID, &u.Email, &u.PasswordHash, &u.FullName, &u.Role, &u.CreatedAt); err != nil {
		return nil, mapErr(err)
	}
	return &u, nil
}

func (s *Store) UserByEmail(ctx context.Context, email string) (*domain.User, error) {
	return scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE lower(email)=lower($1)`, email))
}

func (s *Store) UserByID(ctx context.Context, id string) (*domain.User, error) {
	return scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id=$1`, id))
}

func (s *Store) ListUsers(ctx context.Context, role string, limit, offset int) ([]domain.User, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+userCols+` FROM users WHERE ($1='' OR role=$1) ORDER BY created_at DESC LIMIT $2 OFFSET $3`, role, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

// ---------- Профиль ----------

func (s *Store) GetProfile(ctx context.Context, userID string) (*domain.StudentProfile, error) {
	return getProfile(ctx, s.pool, userID, "")
}

// UpdateProfile — атомарное изменение профиля: строка блокируется (SELECT … FOR UPDATE),
// fn меняет свежую версию, результат сохраняется в той же транзакции. Параллельные запросы
// (два чата, правка профиля, закрытый курс) выстраиваются в очередь и не перетирают друг друга.
func (s *Store) UpdateProfile(ctx context.Context, userID string, fn func(*domain.StudentProfile) error) (*domain.StudentProfile, error) {
	var out *domain.StudentProfile
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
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

// CreditCourse отмечает, что прирост навыков за курс начислен, и в той же транзакции
// применяет его к профилю (fn). Возвращает false, если прирост уже был начислен раньше.
func (s *Store) CreditCourse(ctx context.Context, userID, courseID string, fn func(*domain.StudentProfile) error) (bool, error) {
	first := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO course_credits(user_id, course_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`, userID, courseID)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		first = true
		p, err := getProfile(ctx, tx, userID, " FOR UPDATE")
		if err != nil {
			return err
		}
		if err := fn(p); err != nil {
			return err
		}
		return saveProfile(ctx, tx, p)
	})
	return first && err == nil, err
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func getProfile(ctx context.Context, q querier, userID, lock string) (*domain.StudentProfile, error) {
	var p domain.StudentProfile
	err := q.QueryRow(ctx, `SELECT user_id, university, faculty, specialty, course_year, city, about, goals,
		skills, interests, "values", constraints, experience, liked_roles, disliked_roles, prefer_format, weekly_hours,
		completeness, missing, updated_at FROM student_profiles WHERE user_id=$1`+lock, userID).Scan(
		&p.UserID, &p.University, &p.Faculty, &p.Specialty, &p.CourseYear, &p.City, &p.About, &p.Goals,
		&p.Skills, &p.Interests, &p.Values, &p.Constraints, &p.Experience, &p.LikedRoles, &p.DislikedRole,
		&p.PreferFormat, &p.WeeklyHours, &p.Completeness, &p.Missing, &p.UpdatedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	return &p, nil
}

// SaveProfile создаёт или целиком перезаписывает профиль. Для изменения существующего профиля
// используй UpdateProfile — он не теряет параллельные правки.
func (s *Store) SaveProfile(ctx context.Context, p *domain.StudentProfile) error {
	return saveProfile(ctx, s.pool, p)
}

func saveProfile(ctx context.Context, q querier, p *domain.StudentProfile) error {
	p.UpdatedAt = time.Now()
	_, err := q.Exec(ctx, `INSERT INTO student_profiles(user_id, university, faculty, specialty, course_year, city, about, goals,
		skills, interests, "values", constraints, experience, liked_roles, disliked_roles, prefer_format, weekly_hours, completeness, missing, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)
		ON CONFLICT (user_id) DO UPDATE SET university=EXCLUDED.university, faculty=EXCLUDED.faculty, specialty=EXCLUDED.specialty,
		course_year=EXCLUDED.course_year, city=EXCLUDED.city, about=EXCLUDED.about, goals=EXCLUDED.goals, skills=EXCLUDED.skills,
		interests=EXCLUDED.interests, "values"=EXCLUDED."values", constraints=EXCLUDED.constraints, experience=EXCLUDED.experience,
		liked_roles=EXCLUDED.liked_roles, disliked_roles=EXCLUDED.disliked_roles, prefer_format=EXCLUDED.prefer_format,
		weekly_hours=EXCLUDED.weekly_hours, completeness=EXCLUDED.completeness, missing=EXCLUDED.missing, updated_at=EXCLUDED.updated_at`,
		p.UserID, p.University, p.Faculty, p.Specialty, p.CourseYear, p.City, p.About, p.Goals,
		nz(p.Skills), nz(p.Interests), nz(p.Values), nz(p.Constraints), nz(p.Experience), nz(p.LikedRoles), nz(p.DislikedRole),
		p.PreferFormat, p.WeeklyHours, p.Completeness, nz(p.Missing), p.UpdatedAt)
	return mapErr(err)
}

// ---------- Тесты / ассессменты ----------

func (s *Store) AddAssessment(ctx context.Context, a *domain.Assessment) error {
	if a.TakenAt.IsZero() {
		a.TakenAt = time.Now()
	}
	err := s.pool.QueryRow(ctx, `INSERT INTO assessments(user_id, source, kind, scores, summary, external_id, taken_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (source, external_id) DO UPDATE SET scores=EXCLUDED.scores, summary=EXCLUDED.summary, taken_at=EXCLUDED.taken_at
		WHERE assessments.user_id = EXCLUDED.user_id
		RETURNING id, created_at`,
		a.UserID, a.Source, a.Kind, a.Scores, a.Summary, nullable(a.ExternalID), a.TakenAt).Scan(&a.ID, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		// тот же внешний ID уже принадлежит другому пользователю — не перезаписываем чужой результат
		return fmt.Errorf("%w: результат с external_id %q уже привязан к другому пользователю", domain.ErrConflict, a.ExternalID)
	}
	return mapErr(err)
}

func (s *Store) ListAssessments(ctx context.Context, userID string) ([]domain.Assessment, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, user_id, source, kind, scores, summary, external_id, taken_at, created_at
		FROM assessments WHERE user_id=$1 ORDER BY taken_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Assessment
	for rows.Next() {
		var a domain.Assessment
		var ext *string
		if err := rows.Scan(&a.ID, &a.UserID, &a.Source, &a.Kind, &a.Scores, &a.Summary, &ext, &a.TakenAt, &a.CreatedAt); err != nil {
			return nil, err
		}
		a.ExternalID = deref(ext)
		out = append(out, a)
	}
	return out, rows.Err()
}

// ---------- Обратная связь / безопасность / LLM ----------

func (s *Store) AddFeedback(ctx context.Context, f *domain.Feedback) error {
	return mapErr(s.pool.QueryRow(ctx, `INSERT INTO feedback(user_id, target_type, target_id, rating, scale, sign, comment)
		VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id, created_at`, f.UserID, f.TargetType, f.TargetID, f.Rating, f.Scale, f.Sign, f.Comment).Scan(&f.ID, &f.CreatedAt))
}

func (s *Store) AddSafetyFlag(ctx context.Context, f *domain.SafetyFlag) error {
	return mapErr(s.pool.QueryRow(ctx, `INSERT INTO safety_flags(user_id, session_id, category, excerpt)
		VALUES ($1,$2,$3,$4) RETURNING id, created_at`, f.UserID, nullable(f.SessionID), f.Category, f.Excerpt).Scan(&f.ID, &f.CreatedAt))
}

func (s *Store) ListSafetyFlags(ctx context.Context, onlyOpen bool) ([]domain.SafetyFlag, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, user_id, session_id, category, excerpt, resolved, created_at
		FROM safety_flags WHERE (NOT $1 OR NOT resolved) ORDER BY created_at DESC LIMIT 200`, onlyOpen)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.SafetyFlag
	for rows.Next() {
		var f domain.SafetyFlag
		var sid *string
		if err := rows.Scan(&f.ID, &f.UserID, &sid, &f.Category, &f.Excerpt, &f.Resolved, &f.CreatedAt); err != nil {
			return nil, err
		}
		f.SessionID = deref(sid)
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) ResolveSafetyFlag(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE safety_flags SET resolved=TRUE WHERE id=$1`, id)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) LogLLMUsage(ctx context.Context, u domain.LLMUsage) {
	_, _ = s.pool.Exec(ctx, `INSERT INTO llm_usage(user_id, provider, model, purpose, input_tokens, output_tokens, latency_ms, ok)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, nullable(u.UserID), u.Provider, u.Model, u.Purpose, u.InputTokens, u.OutputTokens, u.LatencyMS, u.OK)
}
