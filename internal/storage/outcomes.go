package storage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pulse/career-assistant/internal/domain"
)

// Outcome — итог студента: приглашение, стажировка, оффер или работа.
type Outcome struct {
	ID           string    `json:"id"`
	UserID       string    `json:"-"`
	Kind         string    `json:"kind"`
	Company      string    `json:"company"`
	Title        string    `json:"title"`
	RoleID       string    `json:"role_id,omitempty"`
	VacancyID    string    `json:"vacancy_id,omitempty"`
	TrajectoryID string    `json:"trajectory_id,omitempty"`
	ViaPlatform  bool      `json:"via_platform"`
	HappenedOn   time.Time `json:"happened_on"`
	Note         string    `json:"note"`
	CreatedAt    time.Time `json:"created_at"`
}

const outcomeCols = `id, user_id, kind, company, title, coalesce(role_id::text, ''), coalesce(vacancy_id::text, ''),
	coalesce(trajectory_id::text, ''), via_platform, happened_on, note, created_at`

func scanOutcome(row pgx.Row) (*Outcome, error) {
	var o Outcome
	if err := row.Scan(&o.ID, &o.UserID, &o.Kind, &o.Company, &o.Title, &o.RoleID, &o.VacancyID, &o.TrajectoryID,
		&o.ViaPlatform, &o.HappenedOn, &o.Note, &o.CreatedAt); err != nil {
		return nil, mapErr(err)
	}
	return &o, nil
}

func (s *Store) AddOutcome(ctx context.Context, o *Outcome) error {
	got, err := scanOutcome(s.pool.QueryRow(ctx, `INSERT INTO outcomes(user_id, kind, company, title, role_id, vacancy_id,
		trajectory_id, via_platform, happened_on, note) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING `+outcomeCols,
		o.UserID, o.Kind, o.Company, o.Title, nullable(o.RoleID), nullable(o.VacancyID), nullable(o.TrajectoryID),
		o.ViaPlatform, o.HappenedOn, o.Note))
	if err != nil {
		return err
	}
	*o = *got
	return nil
}

func (s *Store) ListOutcomes(ctx context.Context, userID string) ([]Outcome, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+outcomeCols+` FROM outcomes WHERE user_id = $1 ORDER BY happened_on DESC, created_at DESC`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []Outcome{}
	for rows.Next() {
		o, err := scanOutcome(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *o)
	}
	return out, mapErr(rows.Err())
}

// DeleteOutcome удаляет запись студента; чужая запись — ErrNotFound.
func (s *Store) DeleteOutcome(ctx context.Context, userID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM outcomes WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// OutcomeKindStat — сколько студентов получили итог такого вида.
type OutcomeKindStat struct {
	Kind        string `json:"kind"`
	Students    int    `json:"students"`
	Records     int    `json:"records"`
	ViaPlatform int    `json:"via_platform"`
}

// OutcomeRoleStat — итоги студентов, принявших траекторию к роли.
type OutcomeRoleStat struct {
	RoleID          string   `json:"role_id"`
	RoleTitle       string   `json:"role_title"`
	Accepted        int      `json:"accepted"`         // студентов с принятой траекторией к роли
	WithOutcome     int      `json:"with_outcome"`     // из них получили стажировку, оффер или работу
	SameRole        int      `json:"same_role"`        // ... именно в этой роли
	MedianDays      *float64 `json:"median_days"`      // от принятия плана до первого итога
	AvgStepsDoneOut *float64 `json:"avg_steps_done_with_outcome"`
	AvgStepsDoneNo  *float64 `json:"avg_steps_done_without"`
}

// OutcomeStats — данные для аналитики итогов. Итогом считаются стажировка, оффер и работа;
// приглашения на собеседование учитываются отдельно в OutcomeKindStat.
func (s *Store) OutcomeStats(ctx context.Context) ([]OutcomeKindStat, []OutcomeRoleStat, error) {
	rows, err := s.pool.Query(ctx, `SELECT kind, count(DISTINCT user_id), count(*), count(*) FILTER (WHERE via_platform)
		FROM outcomes GROUP BY kind ORDER BY kind`)
	if err != nil {
		return nil, nil, mapErr(err)
	}
	kinds := []OutcomeKindStat{}
	for rows.Next() {
		var k OutcomeKindStat
		if err := rows.Scan(&k.Kind, &k.Students, &k.Records, &k.ViaPlatform); err != nil {
			rows.Close()
			return nil, nil, mapErr(err)
		}
		kinds = append(kinds, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, mapErr(err)
	}

	rows, err = s.pool.Query(ctx, `
WITH acc AS ( -- первая принятая траектория студента к каждой роли
  SELECT DISTINCT ON (t.user_id, t.role_id) t.id, t.user_id, t.role_id, coalesce(t.started_at, t.updated_at) AS accepted_at
    FROM trajectories t
   WHERE t.role_id IS NOT NULL AND t.status IN ('active', 'completed')
   ORDER BY t.user_id, t.role_id, coalesce(t.started_at, t.updated_at)
),
done AS (
  SELECT ts.trajectory_id, count(*) FILTER (WHERE ts.status = 'done')::float AS n FROM trajectory_steps ts GROUP BY 1
),
res AS (
  SELECT a.role_id, a.user_id, coalesce(d.n, 0) AS steps_done,
         min(o.happened_on) FILTER (WHERE o.id IS NOT NULL) AS first_on,
         bool_or(o.role_id = a.role_id) AS same_role, a.accepted_at
    FROM acc a
    LEFT JOIN done d ON d.trajectory_id = a.id
    LEFT JOIN outcomes o ON o.user_id = a.user_id AND o.kind IN ('internship', 'offer', 'job')
                        AND o.happened_on >= a.accepted_at::date - 1
   GROUP BY a.role_id, a.user_id, d.n, a.accepted_at
)
SELECT r.role_id::text, jr.title, count(*), count(*) FILTER (WHERE first_on IS NOT NULL),
       count(*) FILTER (WHERE same_role),
       percentile_cont(0.5) WITHIN GROUP (ORDER BY first_on - accepted_at::date) FILTER (WHERE first_on IS NOT NULL),
       avg(steps_done) FILTER (WHERE first_on IS NOT NULL), avg(steps_done) FILTER (WHERE first_on IS NULL)
  FROM res r JOIN job_roles jr ON jr.id = r.role_id
 GROUP BY r.role_id, jr.title
 ORDER BY count(*) FILTER (WHERE first_on IS NOT NULL) DESC, count(*) DESC, jr.title`)
	if err != nil {
		return nil, nil, mapErr(err)
	}
	defer rows.Close()
	roles := []OutcomeRoleStat{}
	for rows.Next() {
		var r OutcomeRoleStat
		if err := rows.Scan(&r.RoleID, &r.RoleTitle, &r.Accepted, &r.WithOutcome, &r.SameRole, &r.MedianDays,
			&r.AvgStepsDoneOut, &r.AvgStepsDoneNo); err != nil {
			return nil, nil, mapErr(err)
		}
		roles = append(roles, r)
	}
	return kinds, roles, mapErr(rows.Err())
}
