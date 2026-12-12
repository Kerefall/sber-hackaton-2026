package storage

import (
	"context"

	"github.com/pulse/career-assistant/internal/domain"
)

// Оценка → знак: −1 и 2 — «не нравится», 1, 4 и 5 — «нравится», 3 — нейтрально.
// Оценки траекторий относятся к их роли, оценки шагов — к курсу, мероприятию или вакансии шага.
// По каждому объекту действует последняя оценка студента.
const ratedTargets = `
WITH raw AS (
  SELECT f.user_id, f.created_at, f.target_type AS kind, f.target_id AS id, f.rating FROM feedback f
   WHERE f.target_type IN ('role', 'course', 'event', 'vacancy') AND ($1 = '' OR f.user_id::text = $1)
  UNION ALL
  SELECT f.user_id, f.created_at, 'plan', t.role_id::text, f.rating FROM feedback f
    JOIN trajectories t ON t.id::text = f.target_id AND t.user_id = f.user_id
   WHERE f.target_type = 'trajectory' AND t.role_id IS NOT NULL AND ($1 = '' OR f.user_id::text = $1)
  UNION ALL
  SELECT f.user_id, f.created_at, ts.kind, ts.ref_id::text, f.rating FROM feedback f
    JOIN trajectory_steps ts ON ts.id::text = f.target_id
    JOIN trajectories t ON t.id = ts.trajectory_id AND t.user_id = f.user_id
   WHERE f.target_type = 'step' AND ts.kind IN ('course', 'event', 'vacancy') AND ts.ref_id IS NOT NULL AND ($1 = '' OR f.user_id::text = $1)
),
last AS (
  SELECT DISTINCT ON (user_id, kind, id) user_id, kind, id,
         CASE WHEN rating IN (-1, 2) THEN -1 WHEN rating IN (1, 4, 5) THEN 1 ELSE 0 END AS sign
    FROM raw ORDER BY user_id, kind, id, created_at DESC
)`

// RatingPrefs — личные оценки студента для подбора.
func (s *Store) RatingPrefs(ctx context.Context, userID string) (*domain.RatingPrefs, error) {
	rows, err := s.pool.Query(ctx, ratedTargets+` SELECT kind, id, sign FROM last WHERE sign <> 0`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	p := &domain.RatingPrefs{Roles: map[string]int{}, Plans: map[string]int{}, Courses: map[string]int{}, Events: map[string]int{}, Vacancies: map[string]int{}}
	for rows.Next() {
		var kind, id string
		var sign int
		if err := rows.Scan(&kind, &id, &sign); err != nil {
			return nil, err
		}
		switch kind {
		case "role":
			p.Roles[id] = sign
		case "plan":
			p.Plans[id] = sign
		case "course":
			p.Courses[id] = sign
		case "event":
			p.Events[id] = sign
		case "vacancy":
			p.Vacancies[id] = sign
		}
	}
	return p, rows.Err()
}

// ItemRating — общие оценки объекта каталога.
type ItemRating struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Likes    int    `json:"likes"`
	Dislikes int    `json:"dislikes"`
}

// CatalogRatings — сколько студентов оценили каждый курс, мероприятие, вакансию и роль.
func (s *Store) CatalogRatings(ctx context.Context) ([]ItemRating, error) {
	rows, err := s.pool.Query(ctx, ratedTargets+`
SELECT kind, id, count(*) FILTER (WHERE sign > 0), count(*) FILTER (WHERE sign < 0)
  FROM last WHERE sign <> 0 GROUP BY kind, id`, "")
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []ItemRating
	for rows.Next() {
		var r ItemRating
		if err := rows.Scan(&r.Kind, &r.ID, &r.Likes, &r.Dislikes); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
