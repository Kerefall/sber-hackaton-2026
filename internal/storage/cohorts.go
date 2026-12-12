package storage

import (
	"context"
	"time"
)

// activitySQL — действия студента, по которым он считается активным на неделе
// (сообщение ассистенту, пройденный шаг, оценка, проверка навыка, собеседование, итог, запись на встречу).
// $1 — начало окна: каждая таблица читается один раз, активность сразу сворачивается до (студент, неделя МСК).
const activitySQL = `
act AS MATERIALIZED (
  SELECT user_id, date_trunc('week', at AT TIME ZONE 'Europe/Moscow') AS week FROM (
    SELECT cs.user_id, m.created_at AS at FROM chat_messages m JOIN chat_sessions cs ON cs.id = m.session_id
     WHERE m.role = 'user' AND m.created_at >= $1
    UNION ALL SELECT t.user_id, st.completed_at FROM trajectory_steps st JOIN trajectories t ON t.id = st.trajectory_id
     WHERE st.completed_at >= $1
    UNION ALL SELECT user_id, created_at FROM feedback WHERE created_at >= $1
    UNION ALL SELECT user_id, started_at FROM skill_check_attempts WHERE started_at >= $1
    UNION ALL SELECT user_id, created_at FROM interviews WHERE created_at >= $1
    UNION ALL SELECT user_id, created_at FROM outcomes WHERE created_at >= $1
    UNION ALL SELECT user_id, created_at FROM event_registrations WHERE created_at >= $1
  ) a GROUP BY 1, 2
)`

// windowStart — понедельник (МСК) недели, с которой начинается окно из weeks недель, включая текущую.
func windowStart(now time.Time, weeks int) time.Time {
	msk := time.FixedZone("MSK", 3*3600)
	d := now.In(msk)
	monday := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, msk).AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
	return monday.AddDate(0, 0, -7*(weeks-1))
}

// CohortRow — недельная когорта: студенты, зарегистрированные на неделе Week (понедельник, МСК).
type CohortRow struct {
	Week   time.Time `json:"week"`
	Size   int       `json:"size"`
	Active []int     `json:"active"` // Active[i] — сколько из когорты были активны на i-й неделе после регистрации (0 — неделя регистрации)
	// воронка внутри когорты
	StartedDialog int `json:"started_dialog"`
	GotPlans      int `json:"got_plans"`
	AcceptedPlan  int `json:"accepted_plan"`
	CompletedStep int `json:"completed_step"`
	SkillChecked  int `json:"skill_checked"`
	Outcome       int `json:"outcome"` // стажировка, оффер или работа
}

// Cohorts — когорты регистрации за последние weeks недель (включая текущую) с удержанием по неделям.
func (s *Store) Cohorts(ctx context.Context, now time.Time, weeks int) ([]CohortRow, error) {
	rows, err := s.pool.Query(ctx, `
WITH `+activitySQL+`,
students AS MATERIALIZED (
  SELECT id, date_trunc('week', created_at AT TIME ZONE 'Europe/Moscow') AS cohort
    FROM users WHERE role = 'student' AND created_at >= $1
), active AS MATERIALIZED (
  SELECT s.id, s.cohort, (extract(epoch FROM a.week - s.cohort) / 604800)::int AS w
    FROM students s JOIN act a ON a.user_id = s.id
)
SELECT s.cohort, count(*) AS size,
       coalesce((SELECT array_agg(n ORDER BY w) FROM (
           SELECT g.w, count(a.id) AS n
             FROM generate_series(0, (extract(epoch FROM date_trunc('week', $2::timestamptz AT TIME ZONE 'Europe/Moscow') - s.cohort) / 604800)::int) AS g(w)
             LEFT JOIN active a ON a.cohort = s.cohort AND a.w = g.w
            GROUP BY g.w) x), '{}') AS active,
       count(*) FILTER (WHERE EXISTS (SELECT 1 FROM chat_sessions c WHERE c.user_id = s.id)),
       count(*) FILTER (WHERE EXISTS (SELECT 1 FROM trajectories t WHERE t.user_id = s.id)),
       count(*) FILTER (WHERE EXISTS (SELECT 1 FROM trajectories t WHERE t.user_id = s.id AND t.started_at IS NOT NULL)),
       count(*) FILTER (WHERE EXISTS (SELECT 1 FROM trajectories t JOIN trajectory_steps st ON st.trajectory_id = t.id
                                       WHERE t.user_id = s.id AND st.status = 'done')),
       count(*) FILTER (WHERE EXISTS (SELECT 1 FROM skill_check_attempts k WHERE k.user_id = s.id AND k.finished_at IS NOT NULL)),
       count(*) FILTER (WHERE EXISTS (SELECT 1 FROM outcomes o WHERE o.user_id = s.id AND o.kind IN ('internship', 'offer', 'job')))
  FROM students s
 GROUP BY s.cohort
 ORDER BY s.cohort`, windowStart(now, weeks), now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CohortRow
	for rows.Next() {
		var c CohortRow
		var active []int64
		if err := rows.Scan(&c.Week, &c.Size, &active, &c.StartedDialog, &c.GotPlans, &c.AcceptedPlan, &c.CompletedStep, &c.SkillChecked, &c.Outcome); err != nil {
			return nil, err
		}
		c.Active = make([]int, len(active))
		for i, n := range active {
			c.Active[i] = int(n)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// WeeklyActive — активные студенты по календарным неделям: всего, новые (неделя регистрации) и вернувшиеся.
type WeeklyActive struct {
	Week     time.Time `json:"week"`
	Active   int       `json:"active"`
	New      int       `json:"new"`
	Returned int       `json:"returning"`
}

func (s *Store) WeeklyActive(ctx context.Context, now time.Time, weeks int) ([]WeeklyActive, error) {
	rows, err := s.pool.Query(ctx, `
WITH `+activitySQL+`
SELECT a.week, count(*),
       count(*) FILTER (WHERE a.week = date_trunc('week', u.created_at AT TIME ZONE 'Europe/Moscow')),
       count(*) FILTER (WHERE a.week > date_trunc('week', u.created_at AT TIME ZONE 'Europe/Moscow'))
  FROM act a JOIN users u ON u.id = a.user_id AND u.role = 'student'
 GROUP BY a.week ORDER BY a.week`, windowStart(now, weeks))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WeeklyActive
	for rows.Next() {
		var w WeeklyActive
		if err := rows.Scan(&w.Week, &w.Active, &w.New, &w.Returned); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}
