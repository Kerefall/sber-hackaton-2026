package storage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// StudentReportRow — строка сводной таблицы студентов для выгрузки куратору.
type StudentReportRow struct {
	ID           string
	Name         string
	Email        string
	RegisteredAt time.Time
	University   string
	City         string
	CourseYear   int
	Completeness float64
	ActiveRole   string // роль активного плана (первого, если их несколько)
	StepsDone    int
	StepsTotal   int
	LastActivity time.Time
	BestOutcome  string // job | offer | internship | interview | ""
	Applications int
	OpenTasks    int
}

func (s *Store) StudentReport(ctx context.Context, limit int) ([]StudentReportRow, error) {
	rows, err := s.pool.Query(ctx, `
SELECT u.id, u.full_name, u.email, u.created_at, coalesce(p.university, ''), coalesce(p.city, ''), coalesce(p.course_year, 0),
  coalesce(p.completeness, 0),
  coalesce((SELECT jr.title FROM trajectories t JOIN job_roles jr ON jr.id = t.role_id
            WHERE t.user_id = u.id AND t.status = 'active' ORDER BY t.started_at NULLS LAST LIMIT 1), ''),
  coalesce((SELECT count(*) FILTER (WHERE ts.status = 'done') FROM trajectory_steps ts JOIN trajectories t ON t.id = ts.trajectory_id
            WHERE t.user_id = u.id AND t.status = 'active'), 0),
  coalesce((SELECT count(*) FROM trajectory_steps ts JOIN trajectories t ON t.id = ts.trajectory_id
            WHERE t.user_id = u.id AND t.status = 'active'), 0),
  greatest(u.created_at,
    (SELECT max(m.created_at) FROM chat_messages m JOIN chat_sessions cs ON cs.id = m.session_id WHERE cs.user_id = u.id AND m.role = 'user'),
    (SELECT max(ts.completed_at) FROM trajectory_steps ts JOIN trajectories t ON t.id = ts.trajectory_id WHERE t.user_id = u.id),
    (SELECT max(r.created_at) FROM event_registrations r WHERE r.user_id = u.id),
    (SELECT max(a.started_at) FROM skill_check_attempts a WHERE a.user_id = u.id)),
  coalesce((SELECT o.kind FROM outcomes o WHERE o.user_id = u.id
            ORDER BY array_position(ARRAY['job', 'offer', 'internship', 'interview'], o.kind) LIMIT 1), ''),
  (SELECT count(*) FROM applications a WHERE a.user_id = u.id),
  (SELECT count(*) FROM staff_notes n WHERE n.student_id = u.id AND n.kind = 'task' AND n.done_at IS NULL)
FROM users u LEFT JOIN student_profiles p ON p.user_id = u.id
WHERE u.role = 'student' ORDER BY u.created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (StudentReportRow, error) {
		var x StudentReportRow
		err := r.Scan(&x.ID, &x.Name, &x.Email, &x.RegisteredAt, &x.University, &x.City, &x.CourseYear, &x.Completeness,
			&x.ActiveRole, &x.StepsDone, &x.StepsTotal, &x.LastActivity, &x.BestOutcome, &x.Applications, &x.OpenTasks)
		return x, err
	})
}
