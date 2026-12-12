package storage

import (
	"context"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
)

// StaleStep — незавершённый шаг траектории, чей курс, мероприятие или вакансия больше недоступны.
type StaleStep struct {
	StepID       string   `json:"step_id"`
	TrajectoryID string   `json:"trajectory_id"`
	UserID       string   `json:"user_id"`
	RoleID       string   `json:"role_id,omitempty"`
	Kind         string   `json:"kind"`
	RefID        string   `json:"ref_id,omitempty"`
	Title        string   `json:"title"`
	Skills       []string `json:"skills"`
	Reason       string   `json:"reason"` // deleted | inactive | past
	TrajStatus   string   `json:"trajectory_status"`
}

// StaleSteps — незавершённые шаги предложенных и активных траекторий со ссылкой на удалённый,
// неактивный или прошедший элемент каталога.
func (s *Store) StaleSteps(ctx context.Context, limit int) ([]StaleStep, error) {
	rows, err := s.pool.Query(ctx, `
SELECT st.id, st.trajectory_id, t.user_id, coalesce(t.role_id::text, ''), st.kind, coalesce(st.ref_id::text, ''), st.title, st.skills,
       CASE st.kind
         WHEN 'course'  THEN CASE WHEN c.id IS NULL THEN 'deleted' ELSE 'inactive' END
         WHEN 'vacancy' THEN CASE WHEN v.id IS NULL THEN 'deleted' ELSE 'inactive' END
         ELSE CASE WHEN e.id IS NULL THEN 'deleted' ELSE 'past' END
       END, t.status
  FROM trajectory_steps st
  JOIN trajectories t ON t.id = st.trajectory_id AND t.status IN ('proposed', 'active')
  LEFT JOIN courses c   ON st.kind = 'course'  AND c.id::text = st.ref_id
  LEFT JOIN events e    ON st.kind = 'event'   AND e.id::text = st.ref_id
  LEFT JOIN vacancies v ON st.kind = 'vacancy' AND v.id::text = st.ref_id
 WHERE st.status IN ('todo', 'in_progress') AND st.kind IN ('course', 'event', 'vacancy')
   AND ((st.kind = 'course'  AND (c.id IS NULL OR NOT c.is_active))
     OR (st.kind = 'event'   AND (e.id IS NULL OR e.starts_at < now()))
     OR (st.kind = 'vacancy' AND (v.id IS NULL OR NOT v.is_active)))
 ORDER BY t.updated_at DESC
 LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StaleStep
	for rows.Next() {
		var x StaleStep
		if err := rows.Scan(&x.StepID, &x.TrajectoryID, &x.UserID, &x.RoleID, &x.Kind, &x.RefID, &x.Title, &x.Skills, &x.Reason, &x.TrajStatus); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// CatalogAge — счётчики свежести каталога.
type CatalogAge struct {
	CoursesActive      int `json:"courses_active"`
	CoursesInactive    int `json:"courses_inactive"`
	CoursesStartPassed int `json:"courses_start_passed"` // активные курсы с прошедшей датой старта набора
	EventsUpcoming     int `json:"events_upcoming"`
	EventsNext30d      int `json:"events_next_30d"`
	EventsPast         int `json:"events_past"`
	VacanciesActive    int `json:"vacancies_active"`
	VacanciesInactive  int `json:"vacancies_inactive"`
	VacanciesOld       int `json:"vacancies_old"` // активные, опубликованы давно — стоит проверить, не закрыты ли
	VacancyOldDays     int `json:"vacancy_old_days"`
}

func (s *Store) CatalogAge(ctx context.Context, now time.Time, oldVacancy time.Duration) (*CatalogAge, error) {
	a := &CatalogAge{VacancyOldDays: int(oldVacancy.Hours() / 24)}
	err := s.pool.QueryRow(ctx, `
SELECT (SELECT count(*) FILTER (WHERE is_active) FROM courses),
       (SELECT count(*) FILTER (WHERE NOT is_active) FROM courses),
       (SELECT count(*) FROM courses WHERE is_active AND starts_at < $1),
       (SELECT count(*) FROM events WHERE starts_at >= $1),
       (SELECT count(*) FROM events WHERE starts_at >= $1 AND starts_at < $1 + interval '30 days'),
       (SELECT count(*) FROM events WHERE starts_at < $1),
       (SELECT count(*) FILTER (WHERE is_active) FROM vacancies),
       (SELECT count(*) FILTER (WHERE NOT is_active) FROM vacancies),
       (SELECT count(*) FROM vacancies WHERE is_active AND published_at < $2)`, now, now.Add(-oldVacancy)).
		Scan(&a.CoursesActive, &a.CoursesInactive, &a.CoursesStartPassed, &a.EventsUpcoming, &a.EventsNext30d, &a.EventsPast,
			&a.VacanciesActive, &a.VacanciesInactive, &a.VacanciesOld)
	return a, err
}

// OldVacancies — активные вакансии, опубликованные раньше границы (самые старые первыми).
func (s *Store) OldVacancies(ctx context.Context, before time.Time, limit int) ([]domain.Vacancy, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+vacancyCols+` FROM vacancies WHERE is_active AND published_at < $1
		ORDER BY published_at LIMIT $2`, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Vacancy
	for rows.Next() {
		v, err := scanVacancy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *v)
	}
	return out, rows.Err()
}

// ReplaceStepRef меняет устаревший шаг на актуальный элемент каталога, только пока шаг не начат и не завершён.
func (s *Store) ReplaceStepRef(ctx context.Context, st *domain.TrajectoryStep) error {
	tag, err := s.pool.Exec(ctx, `UPDATE trajectory_steps SET kind=$2, ref_id=$3, title=$4, description=$5, skills=$6,
		week_from=$7, week_to=$8 WHERE id=$1 AND status IN ('todo', 'in_progress')`,
		st.ID, st.Kind, nullable(st.RefID), st.Title, st.Description, st.Skills, st.WeekFrom, st.WeekTo)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrConflict
	}
	_, err = s.pool.Exec(ctx, `UPDATE trajectories SET updated_at=now() WHERE id=$1`, st.TrajectoryID)
	return mapErr(err)
}
