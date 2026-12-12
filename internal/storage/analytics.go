package storage

import "context"

type Overview struct {
	Students            int            `json:"students"`
	Sessions            int            `json:"sessions"`
	Messages            int            `json:"messages"`
	Trajectories        map[string]int `json:"trajectories_by_status"`
	StepsTotal          int            `json:"steps_total"`
	StepsDone           int            `json:"steps_done"`
	OpenSafetyFlags     int            `json:"open_safety_flags"`
	AvgProfileComplete  float64        `json:"avg_profile_completeness"`
	AvgTrajectoryRating float64        `json:"avg_trajectory_rating"`
	LLMInputTokens      int64          `json:"llm_input_tokens"`
	LLMOutputTokens     int64          `json:"llm_output_tokens"`
	LLMErrors           int            `json:"llm_errors"`
}

func (s *Store) Overview(ctx context.Context) (*Overview, error) {
	o := &Overview{Trajectories: map[string]int{}}
	err := s.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM users WHERE role='student'),
		(SELECT count(*) FROM chat_sessions),
		(SELECT count(*) FROM chat_messages),
		(SELECT count(*) FROM trajectory_steps s JOIN trajectories t ON t.id=s.trajectory_id WHERE t.status='active'),
		(SELECT count(*) FROM trajectory_steps s JOIN trajectories t ON t.id=s.trajectory_id WHERE t.status='active' AND s.status='done'),
		(SELECT count(*) FROM safety_flags WHERE NOT resolved),
		(SELECT coalesce(avg(completeness),0) FROM student_profiles p JOIN users u ON u.id=p.user_id WHERE u.role='student'),
		(SELECT coalesce(avg(rating),0) FROM feedback WHERE target_type='trajectory' AND scale='stars'),
		(SELECT coalesce(sum(input_tokens),0) FROM llm_usage),
		(SELECT coalesce(sum(output_tokens),0) FROM llm_usage),
		(SELECT count(*) FROM llm_usage WHERE NOT ok)`).Scan(
		&o.Students, &o.Sessions, &o.Messages, &o.StepsTotal, &o.StepsDone, &o.OpenSafetyFlags, &o.AvgProfileComplete,
		&o.AvgTrajectoryRating, &o.LLMInputTokens, &o.LLMOutputTokens, &o.LLMErrors)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT status, count(*) FROM trajectories GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		o.Trajectories[st] = n
	}
	return o, rows.Err()
}

type RoleStat struct {
	RoleID   string  `json:"role_id"`
	Title    string  `json:"title"`
	Area     string  `json:"area"`
	Proposed int     `json:"proposed"`
	Accepted int     `json:"accepted"`
	AvgScore float64 `json:"avg_match_score"`
}

func (s *Store) RoleStats(ctx context.Context) ([]RoleStat, error) {
	rows, err := s.pool.Query(ctx, `SELECT r.id, r.title, r.area, count(t.id),
		count(t.id) FILTER (WHERE t.status='active'), coalesce(avg(t.match_score),0)
		FROM job_roles r LEFT JOIN trajectories t ON t.role_id=r.id
		GROUP BY r.id ORDER BY count(t.id) DESC, r.title`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RoleStat
	for rows.Next() {
		var r RoleStat
		if err := rows.Scan(&r.RoleID, &r.Title, &r.Area, &r.Proposed, &r.Accepted, &r.AvgScore); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type GapStat struct {
	Skill    string  `json:"skill"`
	Name     string  `json:"name"`
	Students int     `json:"students"`
	AvgGap   float64 `json:"avg_gap"`
}

// SkillGaps — какие навыки чаще всего «проседают» у студентов относительно выбранных ролей.
func (s *Store) SkillGaps(ctx context.Context) ([]GapStat, error) {
	rows, err := s.pool.Query(ctx, `SELECT g->>'skill', max(g->>'name'), count(DISTINCT t.user_id),
		avg((g->>'required')::float - (g->>'current')::float)
		FROM trajectories t, jsonb_array_elements(t.gaps) g
		WHERE t.status <> 'archived'
		GROUP BY g->>'skill' ORDER BY count(DISTINCT t.user_id) DESC, 4 DESC LIMIT 50`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GapStat
	for rows.Next() {
		var g GapStat
		if err := rows.Scan(&g.Skill, &g.Name, &g.Students, &g.AvgGap); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

type ItemDemand struct {
	RefID     string `json:"ref_id"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Planned   int    `json:"planned"`
	Completed int    `json:"completed"`
}

// CatalogDemand — какие курсы / мероприятия / вакансии чаще всего попадают в траектории.
func (s *Store) CatalogDemand(ctx context.Context) ([]ItemDemand, error) {
	rows, err := s.pool.Query(ctx, `SELECT s.ref_id::text, s.kind, max(s.title), count(*), count(*) FILTER (WHERE s.status='done')
		FROM trajectory_steps s JOIN trajectories t ON t.id=s.trajectory_id
		WHERE s.ref_id IS NOT NULL AND t.status <> 'archived'
		GROUP BY s.ref_id, s.kind ORDER BY count(*) DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ItemDemand
	for rows.Next() {
		var d ItemDemand
		if err := rows.Scan(&d.RefID, &d.Kind, &d.Title, &d.Planned, &d.Completed); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

type Funnel struct {
	Registered        int `json:"registered"`
	ProfileHalfFilled int `json:"profile_half_filled"`
	StartedDialog     int `json:"started_dialog"`
	GotTrajectories   int `json:"got_trajectories"`
	AcceptedPlan      int `json:"accepted_plan"`
	CompletedStep     int `json:"completed_step"`
}

func (s *Store) Funnel(ctx context.Context) (*Funnel, error) {
	f := &Funnel{}
	err := s.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM users WHERE role='student'),
		(SELECT count(*) FROM student_profiles p JOIN users u ON u.id=p.user_id WHERE u.role='student' AND p.completeness >= 0.5),
		(SELECT count(DISTINCT user_id) FROM chat_sessions),
		(SELECT count(DISTINCT user_id) FROM trajectories),
		(SELECT count(DISTINCT user_id) FROM trajectories WHERE status='active'),
		(SELECT count(DISTINCT t.user_id) FROM trajectories t JOIN trajectory_steps s ON s.trajectory_id=t.id WHERE s.status='done')`).Scan(
		&f.Registered, &f.ProfileHalfFilled, &f.StartedDialog, &f.GotTrajectories, &f.AcceptedPlan, &f.CompletedStep)
	return f, err
}

type UsageStat struct {
	Purpose      string  `json:"purpose"`
	Calls        int     `json:"calls"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	AvgLatencyMS float64 `json:"avg_latency_ms"`
	Errors       int     `json:"errors"`
}

func (s *Store) LLMUsageStats(ctx context.Context) ([]UsageStat, error) {
	rows, err := s.pool.Query(ctx, `SELECT purpose, count(*), sum(input_tokens), sum(output_tokens), avg(latency_ms),
		count(*) FILTER (WHERE NOT ok) FROM llm_usage GROUP BY purpose ORDER BY count(*) DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UsageStat
	for rows.Next() {
		var u UsageStat
		if err := rows.Scan(&u.Purpose, &u.Calls, &u.InputTokens, &u.OutputTokens, &u.AvgLatencyMS, &u.Errors); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
