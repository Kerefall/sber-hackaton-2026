package storage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pulse/career-assistant/internal/domain"
)

// RiskFacts — сырые данные о студенте для сигналов риска.
type RiskFacts struct {
	UserID         string
	Name           string
	Email          string
	RegisteredAt   time.Time
	LastActivity   time.Time // последнее действие: реплика, шаг, запись, проверка, собеседование
	UserMessages   int
	ProfileFilled  bool
	ActiveTraj     int
	EverAccepted   bool
	NoShows60d     int
	OpenFlags      int
	FlagCategories []string
	LastInterview  *float64 // балл последнего завершённого собеседования
	HasJob         bool     // за 90 дней сообщил о стажировке, оффере или работе
	AckedAt        *time.Time
	AckedBy        string
	AckNote        string
	AckSignals     []string
}

// RiskFacts собирает данные по всем студентам одним запросом (или по одному, если userID задан).
func (s *Store) RiskFacts(ctx context.Context, userID string) ([]RiskFacts, error) {
	rows, err := s.pool.Query(ctx, `
WITH st AS (SELECT id, full_name, email, created_at FROM users WHERE role = 'student' AND ($1 = '' OR id::text = $1)),
msg AS (SELECT cs.user_id, count(*) AS n, max(m.created_at) AS last FROM chat_messages m
        JOIN chat_sessions cs ON cs.id = m.session_id WHERE m.role = 'user' GROUP BY cs.user_id),
steps AS (SELECT t.user_id, max(ts.completed_at) AS last FROM trajectory_steps ts JOIN trajectories t ON t.id = ts.trajectory_id
        WHERE ts.completed_at IS NOT NULL GROUP BY t.user_id),
traj AS (SELECT user_id, count(*) FILTER (WHERE status = 'active') AS active,
        bool_or(status IN ('active', 'completed', 'archived') AND started_at IS NOT NULL) AS ever FROM trajectories GROUP BY user_id),
reg AS (SELECT user_id, max(created_at) AS last,
        count(*) FILTER (WHERE status = 'no_show' AND updated_at > now() - interval '60 days') AS no_show
        FROM event_registrations GROUP BY user_id),
chk AS (SELECT user_id, max(started_at) AS last FROM skill_check_attempts GROUP BY user_id),
iv AS (SELECT DISTINCT ON (user_id) user_id, created_at AS last,
        CASE WHEN status = 'finished' THEN (summary->>'score')::float8 END AS score
        FROM interviews ORDER BY user_id, created_at DESC),
oc AS (SELECT user_id, max(created_at) AS last,
        bool_or(kind IN ('internship', 'offer', 'job') AND happened_on > current_date - 90) AS job FROM outcomes GROUP BY user_id),
fl AS (SELECT user_id, count(*) AS n, array_agg(DISTINCT category) AS cats FROM safety_flags WHERE NOT resolved GROUP BY user_id)
SELECT st.id, st.full_name, st.email, st.created_at,
       greatest(st.created_at, msg.last, steps.last, reg.last, chk.last, iv.last, oc.last),
       coalesce(msg.n, 0),
       EXISTS (SELECT 1 FROM student_profiles p WHERE p.user_id = st.id AND p.completeness >= 0.5),
       coalesce(traj.active, 0), coalesce(traj.ever, false), coalesce(reg.no_show, 0),
       coalesce(fl.n, 0), coalesce(fl.cats, '{}'), iv.score, coalesce(oc.job, false),
       ra.acked_at, coalesce(ab.full_name, ''), coalesce(ra.note, ''), coalesce(ra.signals, '{}')
FROM st
LEFT JOIN msg ON msg.user_id = st.id LEFT JOIN steps ON steps.user_id = st.id LEFT JOIN traj ON traj.user_id = st.id
LEFT JOIN reg ON reg.user_id = st.id LEFT JOIN chk ON chk.user_id = st.id LEFT JOIN iv ON iv.user_id = st.id
LEFT JOIN oc ON oc.user_id = st.id LEFT JOIN fl ON fl.user_id = st.id LEFT JOIN risk_acks ra ON ra.user_id = st.id LEFT JOIN users ab ON ab.id = ra.acked_by`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (RiskFacts, error) {
		var f RiskFacts
		err := r.Scan(&f.UserID, &f.Name, &f.Email, &f.RegisteredAt, &f.LastActivity, &f.UserMessages, &f.ProfileFilled,
			&f.ActiveTraj, &f.EverAccepted, &f.NoShows60d, &f.OpenFlags, &f.FlagCategories, &f.LastInterview, &f.HasJob,
			&f.AckedAt, &f.AckedBy, &f.AckNote, &f.AckSignals)
		return f, err
	})
}

func (s *Store) AckRisk(ctx context.Context, userID, curatorID, note string, signals []string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO risk_acks(user_id, acked_by, note, signals) VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id) DO UPDATE SET acked_by = EXCLUDED.acked_by, note = EXCLUDED.note, signals = EXCLUDED.signals, acked_at = now()`,
		userID, curatorID, note, signals)
	return mapErr(err)
}

// ActiveTrajectoriesOf — активные траектории с шагами для студентов из списка (для расчёта темпа).
func (s *Store) ActiveTrajectoriesOf(ctx context.Context, userIDs []string) (map[string][]domain.Trajectory, error) {
	out := map[string][]domain.Trajectory{}
	if len(userIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+trajCols+` FROM trajectories t LEFT JOIN job_roles r ON r.id=t.role_id
		WHERE t.status = 'active' AND t.user_id = ANY($1::uuid[])`, userIDs)
	if err != nil {
		return nil, mapErr(err)
	}
	var all []domain.Trajectory
	for rows.Next() {
		t, err := scanTrajectory(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, *t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ids := make([]string, len(all))
	for i, t := range all {
		ids[i] = t.ID
	}
	srows, err := s.pool.Query(ctx, `SELECT id, trajectory_id, ord, kind, ref_id, title, description, skills, week_from, week_to,
		status, completed_at FROM trajectory_steps WHERE trajectory_id = ANY($1::uuid[]) ORDER BY trajectory_id, ord`, ids)
	if err != nil {
		return nil, mapErr(err)
	}
	steps := map[string][]domain.TrajectoryStep{}
	for srows.Next() {
		st, err := scanStep(srows)
		if err != nil {
			srows.Close()
			return nil, err
		}
		steps[st.TrajectoryID] = append(steps[st.TrajectoryID], *st)
	}
	srows.Close()
	for _, t := range all {
		t.Steps = steps[t.ID]
		out[t.UserID] = append(out[t.UserID], t)
	}
	return out, srows.Err()
}
