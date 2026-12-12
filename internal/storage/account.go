package storage

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
)

// exportQueries — всё, что хранится о пользователе. Секреты (хеш пароля, хеши кодов и ссылок)
// не выгружаются. $1 — id пользователя.
var exportQueries = []struct{ key, sql string }{
	{"account", `SELECT id, email, full_name, role, created_at FROM users WHERE id = $1`},
	{"profile", `SELECT * FROM student_profiles WHERE user_id = $1`},
	{"assessments", `SELECT * FROM assessments WHERE user_id = $1 ORDER BY 1`},
	{"skill_checks", `SELECT id, skill, answers, correct, total, level, status, started_at, finished_at
		FROM skill_check_attempts WHERE user_id = $1 ORDER BY started_at`},
	{"chat_sessions", `SELECT * FROM chat_sessions WHERE user_id = $1 ORDER BY created_at`},
	{"chat_messages", `SELECT m.* FROM chat_messages m JOIN chat_sessions s ON s.id = m.session_id
		WHERE s.user_id = $1 ORDER BY m.created_at`},
	{"trajectories", `SELECT * FROM trajectories WHERE user_id = $1 ORDER BY created_at`},
	{"trajectory_steps", `SELECT st.* FROM trajectory_steps st JOIN trajectories t ON t.id = st.trajectory_id
		WHERE t.user_id = $1 ORDER BY st.trajectory_id, st.ord`},
	{"course_credits", `SELECT * FROM course_credits WHERE user_id = $1`},
	{"event_registrations", `SELECT r.*, e.title AS event_title, e.starts_at AS event_starts_at FROM event_registrations r
		JOIN events e ON e.id = r.event_id WHERE r.user_id = $1 ORDER BY r.created_at`},
	{"notifications", `SELECT id, kind, title, body, ref_kind, ref_id, read_at, created_at, tg_sent_at
		FROM notifications WHERE user_id = $1 ORDER BY created_at`},
	{"portfolio", `SELECT * FROM portfolio_items WHERE user_id = $1 ORDER BY created_at`},
	{"feedback", `SELECT * FROM feedback WHERE user_id = $1 ORDER BY created_at`},
	{"safety_flags", `SELECT * FROM safety_flags WHERE user_id = $1 ORDER BY created_at`},
	{"telegram", `SELECT username, kinds, linked_at FROM telegram_links WHERE user_id = $1`},
	{"calendar_feed", `SELECT created_at FROM calendar_feeds WHERE user_id = $1`},
	{"interviews", `SELECT role_title, questions, answers, status, summary, created_at, finished_at FROM interviews WHERE user_id = $1 ORDER BY created_at`},
	{"outcomes", `SELECT kind, company, title, role_id, vacancy_id, trajectory_id, via_platform, happened_on, note, created_at FROM outcomes WHERE user_id = $1 ORDER BY happened_on`},
	{"applications", `SELECT company, title, url, kind, status, history, applied_on, next_step, next_step_at, note, created_at, updated_at
		FROM applications WHERE user_id = $1 ORDER BY created_at`},
	{"llm_usage", `SELECT purpose, model, input_tokens, output_tokens, ok, created_at FROM llm_usage WHERE user_id = $1 ORDER BY created_at`},
}

// ExportUserData собирает все данные пользователя в одной транзакции (согласованный снимок).
func (s *Store) ExportUserData(ctx context.Context, userID string) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		for _, q := range exportQueries {
			var raw []byte
			if err := tx.QueryRow(ctx, `SELECT coalesce(json_agg(t), '[]'::json) FROM (`+q.sql+`) t`, userID).Scan(&raw); err != nil {
				return err
			}
			out[q.key] = raw
		}
		return nil
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// ActiveRegistrations — мероприятия, где у пользователя есть место или очередь (их нужно освободить).
func (s *Store) ActiveRegistrations(ctx context.Context, userID string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT r.event_id FROM event_registrations r JOIN events e ON e.id = r.event_id
		WHERE r.user_id = $1 AND r.status IN ('registered', 'waitlisted') AND e.starts_at > now()`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// DeleteUser удаляет пользователя и всё связанное (каскадом). Статистика расхода LLM сохраняется
// обезличенной.
func (s *Store) DeleteUser(ctx context.Context, userID string) error {
	return mapErr(pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE llm_usage SET user_id = NULL WHERE user_id = $1`, userID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		return nil
	}))
}

// UserExists — для проверки токена удалённого пользователя.
func (s *Store) UserExists(ctx context.Context, userID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)`, userID).Scan(&ok)
	return ok, mapErr(err)
}
