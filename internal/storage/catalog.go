package storage

import (
	"context"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
)

// ---------- Навыки ----------

func (s *Store) UpsertSkill(ctx context.Context, sk domain.Skill) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO skills(id, name, category, aliases) VALUES ($1,$2,$3,$4)
		ON CONFLICT (id) DO UPDATE SET name=EXCLUDED.name, category=EXCLUDED.category, aliases=EXCLUDED.aliases`,
		sk.ID, sk.Name, sk.Category, nz(sk.Aliases))
	return mapErr(err)
}

func (s *Store) ListSkills(ctx context.Context) ([]domain.Skill, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, category, aliases FROM skills ORDER BY category, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Skill
	for rows.Next() {
		var sk domain.Skill
		if err := rows.Scan(&sk.ID, &sk.Name, &sk.Category, &sk.Aliases); err != nil {
			return nil, err
		}
		out = append(out, sk)
	}
	return out, rows.Err()
}

func (s *Store) DeleteSkill(ctx context.Context, id string) error {
	return s.deleteBy(ctx, "skills", id)
}

// ---------- Роли ----------

const roleCols = `id, external_id, title, area, description, day_in_life, skills, tags, "values", salary_from, salary_to, outlook, entry_level, created_at`

func scanRole(row interface{ Scan(...any) error }) (*domain.JobRole, error) {
	var r domain.JobRole
	var ext *string
	if err := row.Scan(&r.ID, &ext, &r.Title, &r.Area, &r.Description, &r.DayInLife, &r.Skills, &r.Tags, &r.Values,
		&r.SalaryFrom, &r.SalaryTo, &r.Outlook, &r.EntryLevel, &r.CreatedAt); err != nil {
		return nil, mapErr(err)
	}
	r.ExternalID = deref(ext)
	return &r, nil
}

func (s *Store) UpsertRole(ctx context.Context, r *domain.JobRole) error {
	args := []any{nullable(r.ExternalID), r.Title, r.Area, r.Description, r.DayInLife, nz(r.Skills), nz(r.Tags), nz(r.Values),
		r.SalaryFrom, r.SalaryTo, r.Outlook, r.EntryLevel}
	if r.ID != "" {
		tag, err := s.pool.Exec(ctx, `UPDATE job_roles SET external_id=$2, title=$3, area=$4, description=$5, day_in_life=$6, skills=$7,
			tags=$8, "values"=$9, salary_from=$10, salary_to=$11, outlook=$12, entry_level=$13 WHERE id=$1`, append([]any{r.ID}, args...)...)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrNotFound
		}
		return nil
	}
	return mapErr(s.pool.QueryRow(ctx, `INSERT INTO job_roles(external_id, title, area, description, day_in_life, skills, tags, "values",
		salary_from, salary_to, outlook, entry_level) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		ON CONFLICT (external_id) DO UPDATE SET title=EXCLUDED.title, area=EXCLUDED.area, description=EXCLUDED.description,
		day_in_life=EXCLUDED.day_in_life, skills=EXCLUDED.skills, tags=EXCLUDED.tags, "values"=EXCLUDED."values",
		salary_from=EXCLUDED.salary_from, salary_to=EXCLUDED.salary_to, outlook=EXCLUDED.outlook, entry_level=EXCLUDED.entry_level
		RETURNING id, created_at`, args...).Scan(&r.ID, &r.CreatedAt))
}

func (s *Store) ListRoles(ctx context.Context) ([]domain.JobRole, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+roleCols+` FROM job_roles ORDER BY area, title`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.JobRole
	for rows.Next() {
		r, err := scanRole(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

func (s *Store) GetRole(ctx context.Context, id string) (*domain.JobRole, error) {
	return scanRole(s.pool.QueryRow(ctx, `SELECT `+roleCols+` FROM job_roles WHERE id=$1`, id))
}

func (s *Store) RoleIDByExternal(ctx context.Context, ext string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `SELECT id FROM job_roles WHERE external_id=$1`, ext).Scan(&id)
	return id, mapErr(err)
}

func (s *Store) DeleteRole(ctx context.Context, id string) error {
	return s.deleteBy(ctx, "job_roles", id)
}

// ---------- Курсы ----------

const courseCols = `id, external_id, title, description, provider, format, level, duration_hours, skills, url, price, starts_at, is_active, kind`

func scanCourse(row interface{ Scan(...any) error }) (*domain.Course, error) {
	var c domain.Course
	var ext *string
	if err := row.Scan(&c.ID, &ext, &c.Title, &c.Description, &c.Provider, &c.Format, &c.Level, &c.DurationHours,
		&c.Skills, &c.URL, &c.Price, &c.StartsAt, &c.IsActive, &c.Kind); err != nil {
		return nil, mapErr(err)
	}
	c.ExternalID = deref(ext)
	return &c, nil
}

func (s *Store) UpsertCourse(ctx context.Context, c *domain.Course) error {
	args := []any{nullable(c.ExternalID), c.Title, c.Description, c.Provider, c.Format, c.Level, c.DurationHours,
		nz(c.Skills), c.URL, c.Price, c.StartsAt, c.IsActive, courseKind(c.Kind)}
	if c.ID != "" {
		tag, err := s.pool.Exec(ctx, `UPDATE courses SET external_id=$2, title=$3, description=$4, provider=$5, format=$6, level=$7,
			duration_hours=$8, skills=$9, url=$10, price=$11, starts_at=$12, is_active=$13, kind=$14 WHERE id=$1`, append([]any{c.ID}, args...)...)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrNotFound
		}
		return nil
	}
	return mapErr(s.pool.QueryRow(ctx, `INSERT INTO courses(external_id, title, description, provider, format, level, duration_hours,
		skills, url, price, starts_at, is_active, kind) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
		ON CONFLICT (external_id) DO UPDATE SET title=EXCLUDED.title, description=EXCLUDED.description, provider=EXCLUDED.provider,
		format=EXCLUDED.format, level=EXCLUDED.level, duration_hours=EXCLUDED.duration_hours, skills=EXCLUDED.skills, url=EXCLUDED.url,
		price=EXCLUDED.price, starts_at=EXCLUDED.starts_at, is_active=EXCLUDED.is_active, kind=EXCLUDED.kind RETURNING id`, args...).Scan(&c.ID))
}

// courseKind — тип материала по умолчанию: обычный курс.
func courseKind(k string) string {
	if k == "" {
		return "course"
	}
	return k
}

func (s *Store) ListCourses(ctx context.Context) ([]domain.Course, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+courseCols+` FROM courses ORDER BY title`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Course
	for rows.Next() {
		c, err := scanCourse(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

func (s *Store) GetCourse(ctx context.Context, id string) (*domain.Course, error) {
	return scanCourse(s.pool.QueryRow(ctx, `SELECT `+courseCols+` FROM courses WHERE id=$1`, id))
}

func (s *Store) DeleteCourse(ctx context.Context, id string) error {
	return s.deleteBy(ctx, "courses", id)
}

// ---------- Мероприятия ----------

const eventCols = `id, external_id, title, kind, description, expert_name, expert_position, starts_at, duration_min, format, location, skills, role_ids, url, capacity`

func scanEvent(row interface{ Scan(...any) error }) (*domain.Event, error) {
	var e domain.Event
	var ext *string
	if err := row.Scan(&e.ID, &ext, &e.Title, &e.Kind, &e.Description, &e.ExpertName, &e.ExpertPosition, &e.StartsAt,
		&e.DurationMin, &e.Format, &e.Location, &e.Skills, &e.RoleIDs, &e.URL, &e.Capacity); err != nil {
		return nil, mapErr(err)
	}
	e.ExternalID = deref(ext)
	return &e, nil
}

func (s *Store) UpsertEvent(ctx context.Context, e *domain.Event) error {
	args := []any{nullable(e.ExternalID), e.Title, e.Kind, e.Description, e.ExpertName, e.ExpertPosition, e.StartsAt,
		e.DurationMin, e.Format, e.Location, nz(e.Skills), nz(e.RoleIDs), e.URL, e.Capacity}
	if e.ID != "" {
		tag, err := s.pool.Exec(ctx, `UPDATE events SET external_id=$2, title=$3, kind=$4, description=$5, expert_name=$6,
			expert_position=$7, starts_at=$8, duration_min=$9, format=$10, location=$11, skills=$12, role_ids=$13, url=$14, capacity=$15
			WHERE id=$1`, append([]any{e.ID}, args...)...)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrNotFound
		}
		return nil
	}
	return mapErr(s.pool.QueryRow(ctx, `INSERT INTO events(external_id, title, kind, description, expert_name, expert_position,
		starts_at, duration_min, format, location, skills, role_ids, url, capacity) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		ON CONFLICT (external_id) DO UPDATE SET title=EXCLUDED.title, kind=EXCLUDED.kind, description=EXCLUDED.description,
		expert_name=EXCLUDED.expert_name, expert_position=EXCLUDED.expert_position, starts_at=EXCLUDED.starts_at,
		duration_min=EXCLUDED.duration_min, format=EXCLUDED.format, location=EXCLUDED.location, skills=EXCLUDED.skills,
		role_ids=EXCLUDED.role_ids, url=EXCLUDED.url, capacity=EXCLUDED.capacity RETURNING id`, args...).Scan(&e.ID))
}

func (s *Store) ListEvents(ctx context.Context, from time.Time) ([]domain.Event, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+eventCols+` FROM events WHERE starts_at >= $1 ORDER BY starts_at`, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

func (s *Store) GetEvent(ctx context.Context, id string) (*domain.Event, error) {
	return scanEvent(s.pool.QueryRow(ctx, `SELECT `+eventCols+` FROM events WHERE id=$1`, id))
}

func (s *Store) DeleteEvent(ctx context.Context, id string) error {
	return s.deleteBy(ctx, "events", id)
}

// ---------- Вакансии ----------

const vacancyCols = `id, external_id, title, company, role_id, level, description, skills, city, format, salary_from, salary_to, url, is_active, published_at`

func scanVacancy(row interface{ Scan(...any) error }) (*domain.Vacancy, error) {
	var v domain.Vacancy
	var ext, role *string
	if err := row.Scan(&v.ID, &ext, &v.Title, &v.Company, &role, &v.Level, &v.Description, &v.Skills, &v.City, &v.Format,
		&v.SalaryFrom, &v.SalaryTo, &v.URL, &v.IsActive, &v.PublishedAt); err != nil {
		return nil, mapErr(err)
	}
	v.ExternalID, v.RoleID = deref(ext), deref(role)
	return &v, nil
}

func (s *Store) UpsertVacancy(ctx context.Context, v *domain.Vacancy) error {
	if v.PublishedAt.IsZero() {
		v.PublishedAt = time.Now()
	}
	args := []any{nullable(v.ExternalID), v.Title, v.Company, nullable(v.RoleID), v.Level, v.Description, nz(v.Skills), v.City,
		v.Format, v.SalaryFrom, v.SalaryTo, v.URL, v.IsActive, v.PublishedAt}
	if v.ID != "" {
		tag, err := s.pool.Exec(ctx, `UPDATE vacancies SET external_id=$2, title=$3, company=$4, role_id=$5, level=$6, description=$7,
			skills=$8, city=$9, format=$10, salary_from=$11, salary_to=$12, url=$13, is_active=$14, published_at=$15 WHERE id=$1`,
			append([]any{v.ID}, args...)...)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrNotFound
		}
		return nil
	}
	return mapErr(s.pool.QueryRow(ctx, `INSERT INTO vacancies(external_id, title, company, role_id, level, description, skills, city,
		format, salary_from, salary_to, url, is_active, published_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		ON CONFLICT (external_id) DO UPDATE SET title=EXCLUDED.title, company=EXCLUDED.company, role_id=EXCLUDED.role_id,
		level=EXCLUDED.level, description=EXCLUDED.description, skills=EXCLUDED.skills, city=EXCLUDED.city, format=EXCLUDED.format,
		salary_from=EXCLUDED.salary_from, salary_to=EXCLUDED.salary_to, url=EXCLUDED.url, is_active=EXCLUDED.is_active,
		published_at=EXCLUDED.published_at RETURNING id`, args...).Scan(&v.ID))
}

func (s *Store) ListVacancies(ctx context.Context) ([]domain.Vacancy, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+vacancyCols+` FROM vacancies ORDER BY published_at DESC`)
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

func (s *Store) GetVacancy(ctx context.Context, id string) (*domain.Vacancy, error) {
	return scanVacancy(s.pool.QueryRow(ctx, `SELECT `+vacancyCols+` FROM vacancies WHERE id=$1`, id))
}

func (s *Store) DeleteVacancy(ctx context.Context, id string) error {
	return s.deleteBy(ctx, "vacancies", id)
}

func (s *Store) deleteBy(ctx context.Context, table, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM `+table+` WHERE id=$1`, id)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) CatalogEmpty(ctx context.Context) (bool, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM job_roles`).Scan(&n)
	return n == 0, err
}
