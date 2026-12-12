package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/csvimport"
	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
	"github.com/pulse/career-assistant/internal/metrics"
	"github.com/pulse/career-assistant/internal/semantic"
)

// ---------- Чтение каталога ----------

type CatalogFilter struct {
	Query  string
	Area   string
	Skill  string
	RoleID string
	Format string
	Limit  int
}

func match(q string, fields ...string) bool {
	if q == "" {
		return true
	}
	q = matching.NormalizeText(q)
	for _, f := range fields {
		if strings.Contains(matching.NormalizeText(f), q) {
			return true
		}
	}
	return false
}

func limitSlice[T any](xs []T, n int) []T {
	if n > 0 && len(xs) > n {
		return xs[:n]
	}
	return xs
}

func (s *Service) ListSkills(ctx context.Context) ([]domain.Skill, error) {
	return s.store.ListSkills(ctx)
}

func (s *Service) ListRoles(ctx context.Context, f CatalogFilter) ([]domain.JobRole, error) {
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	var out []domain.JobRole
	for _, r := range cat.Roles {
		if f.Area != "" && !strings.EqualFold(r.Area, f.Area) {
			continue
		}
		if !match(f.Query, append([]string{r.Title, r.Description, r.Area}, r.Tags...)...) {
			continue
		}
		if f.Skill != "" && !roleHasSkill(r, f.Skill) {
			continue
		}
		out = append(out, r)
	}
	return limitSlice(out, f.Limit), nil
}

func roleHasSkill(r domain.JobRole, skill string) bool {
	for _, s := range r.Skills {
		if s.Skill == skill {
			return true
		}
	}
	return false
}

// RoleDetails — карточка роли со связанными курсами, мероприятиями и вакансиями.
type RoleDetails struct {
	Role      *domain.JobRole   `json:"role"`
	Courses   []domain.Course   `json:"courses"`
	Events    []domain.Event    `json:"events"`
	Vacancies []domain.Vacancy  `json:"vacancies"`
	SkillInfo map[string]string `json:"skill_names"`
}

func (s *Service) RoleDetails(ctx context.Context, id string) (*RoleDetails, error) {
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	r := cat.Role(id)
	if r == nil {
		return nil, domain.ErrNotFound
	}
	d := &RoleDetails{Role: r, SkillInfo: map[string]string{}}
	need := map[string]bool{}
	for _, rs := range r.Skills {
		need[rs.Skill] = true
		d.SkillInfo[rs.Skill] = cat.SkillName(rs.Skill)
	}
	for _, c := range cat.Courses {
		for _, cs := range c.Skills {
			if need[cs.Skill] {
				d.Courses = append(d.Courses, c)
				break
			}
		}
	}
	for _, e := range cat.Events {
		if contains(e.RoleIDs, r.ID) {
			d.Events = append(d.Events, e)
		}
	}
	for _, v := range cat.Vacancies {
		if v.RoleID == r.ID {
			d.Vacancies = append(d.Vacancies, v)
		}
	}
	return d, nil
}

func (s *Service) ListCourses(ctx context.Context, f CatalogFilter) ([]domain.Course, error) {
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	var out []domain.Course
	for _, c := range cat.Courses {
		if f.Format != "" && c.Format != f.Format {
			continue
		}
		if !match(f.Query, c.Title, c.Description, c.Provider) {
			continue
		}
		if f.Skill != "" {
			ok := false
			for _, cs := range c.Skills {
				ok = ok || cs.Skill == f.Skill
			}
			if !ok {
				continue
			}
		}
		out = append(out, c)
	}
	return limitSlice(out, f.Limit), nil
}

func (s *Service) ListEvents(ctx context.Context, f CatalogFilter) ([]domain.Event, error) {
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	var out []domain.Event
	for _, e := range cat.Events {
		if f.RoleID != "" && !contains(e.RoleIDs, f.RoleID) {
			continue
		}
		if f.Skill != "" && !contains(e.Skills, f.Skill) {
			continue
		}
		if f.Format != "" && e.Format != f.Format {
			continue
		}
		if !match(f.Query, e.Title, e.Description, e.ExpertName, e.ExpertPosition) {
			continue
		}
		out = append(out, e)
	}
	return limitSlice(out, f.Limit), nil
}

func (s *Service) ListVacancies(ctx context.Context, f CatalogFilter) ([]domain.Vacancy, error) {
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	var out []domain.Vacancy
	for _, v := range cat.Vacancies {
		if f.RoleID != "" && v.RoleID != f.RoleID {
			continue
		}
		if f.Format != "" && v.Format != f.Format {
			continue
		}
		if !match(f.Query, v.Title, v.Company, v.Description, v.City) {
			continue
		}
		out = append(out, v)
	}
	return limitSlice(out, f.Limit), nil
}

// ---------- Изменение каталога (куратор/админ) ----------

func (s *Service) normalizeRequired(cat *matching.Catalog, xs []domain.RequiredSkill) ([]domain.RequiredSkill, []string) {
	var out []domain.RequiredSkill
	var unknown []string
	for _, x := range xs {
		id, ok := cat.NormalizeSkill(x.Skill)
		if !ok {
			unknown = append(unknown, x.Skill)
			continue
		}
		x.Skill = id
		x.Level = clamp(x.Level, 1, 5)
		if x.Weight <= 0 || x.Weight > 1 {
			x.Weight = 0.5
		}
		out = append(out, x)
	}
	return out, unknown
}

func (s *Service) SaveSkill(ctx context.Context, sk domain.Skill) error {
	sk.ID = strings.TrimSpace(strings.ToLower(sk.ID))
	if sk.ID == "" || sk.Name == "" {
		return fmt.Errorf("%w: id и name обязательны", domain.ErrValidation)
	}
	if sk.Category != domain.SkillSoft {
		sk.Category = domain.SkillHard
	}
	if err := s.store.UpsertSkill(ctx, sk); err != nil {
		return err
	}
	_, err := s.ReloadCatalog(ctx)
	return err
}

func (s *Service) SaveRole(ctx context.Context, r *domain.JobRole) ([]string, error) {
	if strings.TrimSpace(r.Title) == "" {
		return nil, fmt.Errorf("%w: title обязателен", domain.ErrValidation)
	}
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	var unknown []string
	r.Skills, unknown = s.normalizeRequired(cat, r.Skills)
	if err := s.store.UpsertRole(ctx, r); err != nil {
		return nil, err
	}
	_, err = s.ReloadCatalog(ctx)
	return unknown, err
}

func (s *Service) SaveCourse(ctx context.Context, c *domain.Course) ([]string, error) {
	if strings.TrimSpace(c.Title) == "" {
		return nil, fmt.Errorf("%w: title обязателен", domain.ErrValidation)
	}
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	var skills []domain.CourseSkill
	var unknown []string
	for _, cs := range c.Skills {
		id, ok := cat.NormalizeSkill(cs.Skill)
		if !ok {
			unknown = append(unknown, cs.Skill)
			continue
		}
		cs.Skill = id
		if cs.Gain <= 0 {
			cs.Gain = 1
		}
		skills = append(skills, cs)
	}
	c.Skills = skills
	if c.Format == "" {
		c.Format = "online"
	}
	if err := s.store.UpsertCourse(ctx, c); err != nil {
		return nil, err
	}
	_, err = s.ReloadCatalog(ctx)
	return unknown, err
}

func (s *Service) SaveEvent(ctx context.Context, e *domain.Event) ([]string, error) {
	if strings.TrimSpace(e.Title) == "" || e.StartsAt.IsZero() {
		return nil, fmt.Errorf("%w: title и starts_at обязательны", domain.ErrValidation)
	}
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	var skills, unknown []string
	for _, sk := range e.Skills {
		if id, ok := cat.NormalizeSkill(sk); ok {
			skills = append(skills, id)
		} else {
			unknown = append(unknown, sk)
		}
	}
	e.Skills = skills
	if err := s.store.UpsertEvent(ctx, e); err != nil {
		return nil, err
	}
	_, err = s.ReloadCatalog(ctx)
	return unknown, err
}

func (s *Service) SaveVacancy(ctx context.Context, v *domain.Vacancy) ([]string, error) {
	if strings.TrimSpace(v.Title) == "" {
		return nil, fmt.Errorf("%w: title обязателен", domain.ErrValidation)
	}
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	var unknown []string
	v.Skills, unknown = s.normalizeRequired(cat, v.Skills)
	if err := s.store.UpsertVacancy(ctx, v); err != nil {
		return nil, err
	}
	_, err = s.ReloadCatalog(ctx)
	return unknown, err
}

func (s *Service) DeleteCatalogItem(ctx context.Context, kind, id string) error {
	var err error
	switch kind {
	case "roles":
		err = s.store.DeleteRole(ctx, id)
	case "courses":
		err = s.store.DeleteCourse(ctx, id)
	case "events":
		err = s.store.DeleteEvent(ctx, id)
	case "vacancies":
		err = s.store.DeleteVacancy(ctx, id)
	case "skills":
		err = s.store.DeleteSkill(ctx, id)
	default:
		return domain.ErrNotFound
	}
	if err != nil {
		return err
	}
	_, err = s.ReloadCatalog(ctx)
	return err
}

// ---------- Пакетный импорт из внешних систем ----------

type ImportPayload struct {
	Skills    []domain.Skill   `json:"skills"`
	Roles     []domain.JobRole `json:"roles"`
	Courses   []domain.Course  `json:"courses"`
	Events    []domain.Event   `json:"events"`
	Vacancies []ImportVacancy  `json:"vacancies"`
}

// ImportVacancy позволяет сослаться на роль по external_id (role_external_id), как это обычно приходит из HR-систем.
type ImportVacancy struct {
	domain.Vacancy
	RoleExternalID string `json:"role_external_id"`
}

type ImportReport struct {
	Created       map[string]int `json:"upserted"`
	Errors        []string       `json:"errors"`
	UnknownSkills []string       `json:"unknown_skills"`
	// SkillSuggestions — близкие по смыслу навыки справочника: подсказка методисту, синонимом чего может быть неизвестное название
	SkillSuggestions map[string][]semantic.SkillSuggestion `json:"skill_suggestions,omitempty"`
}

// Import — идемпотентная загрузка (upsert по external_id). Неизвестные навыки не теряются молча:
// они возвращаются в отчёте, чтобы методист добавил их в справочник или синонимы.
func (s *Service) Import(ctx context.Context, in ImportPayload) (*ImportReport, error) {
	rep := &ImportReport{Created: map[string]int{}}
	unknown := map[string]bool{}
	addUnknown := func(xs []string) {
		for _, x := range xs {
			unknown[x] = true
		}
	}
	for _, sk := range in.Skills {
		if err := s.SaveSkill(ctx, sk); err != nil {
			rep.Errors = append(rep.Errors, fmt.Sprintf("skill %s: %v", sk.ID, err))
			continue
		}
		rep.Created["skills"]++
	}
	for i := range in.Roles {
		r := &in.Roles[i]
		u, err := s.SaveRole(ctx, r)
		if err != nil {
			rep.Errors = append(rep.Errors, fmt.Sprintf("role %q: %v", r.Title, err))
			continue
		}
		addUnknown(u)
		rep.Created["roles"]++
	}
	for i := range in.Courses {
		c := &in.Courses[i]
		u, err := s.SaveCourse(ctx, c)
		if err != nil {
			rep.Errors = append(rep.Errors, fmt.Sprintf("course %q: %v", c.Title, err))
			continue
		}
		addUnknown(u)
		rep.Created["courses"]++
	}
	for i := range in.Events {
		e := &in.Events[i]
		e.RoleIDs = s.resolveRoleRefs(ctx, e.RoleIDs)
		u, err := s.SaveEvent(ctx, e)
		if err != nil {
			rep.Errors = append(rep.Errors, fmt.Sprintf("event %q: %v", e.Title, err))
			continue
		}
		addUnknown(u)
		rep.Created["events"]++
	}
	for i := range in.Vacancies {
		v := &in.Vacancies[i]
		if v.RoleID == "" && v.RoleExternalID != "" {
			if id, err := s.store.RoleIDByExternal(ctx, v.RoleExternalID); err == nil {
				v.RoleID = id
			} else {
				rep.Errors = append(rep.Errors, fmt.Sprintf("vacancy %q: роль %s не найдена", v.Title, v.RoleExternalID))
				continue
			}
		}
		u, err := s.SaveVacancy(ctx, &v.Vacancy)
		if err != nil {
			rep.Errors = append(rep.Errors, fmt.Sprintf("vacancy %q: %v", v.Title, err))
			continue
		}
		addUnknown(u)
		rep.Created["vacancies"]++
	}
	for k := range unknown {
		rep.UnknownSkills = append(rep.UnknownSkills, k)
	}
	sort.Strings(rep.UnknownSkills)
	rep.SkillSuggestions = s.suggestSkills(ctx, rep.UnknownSkills)
	return rep, nil
}

// resolveRoleRefs позволяет указывать роли мероприятия как UUID или как external_id.
func (s *Service) resolveRoleRefs(ctx context.Context, refs []string) []string {
	var out []string
	for _, r := range refs {
		if id, err := s.store.RoleIDByExternal(ctx, r); err == nil {
			out = append(out, id)
		} else if errors.Is(err, domain.ErrNotFound) && len(r) == 36 {
			out = append(out, r)
		}
	}
	return out
}

func parseTime(v string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.Parse(layout, v); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("bad time %q", v)
}

// CSVImportReport — итог загрузки таблицы.
type CSVImportReport struct {
	Kind      string               `json:"kind"`
	DryRun    bool                 `json:"dry_run"`
	Encoding  string               `json:"encoding"`
	Delimiter string               `json:"delimiter"`
	Columns   []string             `json:"columns"`
	Ignored   []string             `json:"ignored_columns"`
	Rows      int                  `json:"rows"`
	Valid     int                  `json:"valid"`
	Errors    []csvimport.RowError `json:"row_errors"`
	Preview   []string             `json:"preview"` // первые распознанные записи
	Saved     bool                 `json:"saved"`
	Import    *ImportReport        `json:"import,omitempty"`
	Hint      string               `json:"hint,omitempty"`
}

// ImportCSV загружает таблицу каталога. Если в строках есть ошибки, по умолчанию ничего не сохраняется:
// куратор правит файл или явно просит загрузить только корректные строки (skipInvalid).
func (s *Service) ImportCSV(ctx context.Context, kind string, data []byte, dryRun, skipInvalid bool) (*CSVImportReport, error) {
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	res, err := csvimport.Parse(kind, data, cat.NormalizeSkill)
	if err != nil {
		return nil, err
	}
	rep := &CSVImportReport{Kind: kind, DryRun: dryRun, Encoding: res.Encoding, Delimiter: res.Delimiter, Columns: res.Columns,
		Ignored: res.Ignored, Rows: res.Rows, Errors: res.Errors, Preview: []string{}}
	if rep.Errors == nil {
		rep.Errors = []csvimport.RowError{}
	}
	var in ImportPayload
	in.Skills, in.Roles, in.Courses, in.Events = res.Skills, res.Roles, res.Courses, res.Events
	for _, v := range res.Vacancies {
		iv := ImportVacancy{Vacancy: v.Vacancy}
		if isUUID(v.RoleRef) {
			iv.RoleID = v.RoleRef
		} else {
			iv.RoleExternalID = v.RoleRef
		}
		in.Vacancies = append(in.Vacancies, iv)
	}
	rep.Valid = len(in.Skills) + len(in.Roles) + len(in.Courses) + len(in.Events) + len(in.Vacancies)
	add := func(t string) {
		if len(rep.Preview) < 5 {
			rep.Preview = append(rep.Preview, t)
		}
	}
	for _, x := range in.Skills {
		add(x.ID + " — " + x.Name)
	}
	for _, x := range in.Roles {
		add(x.Title)
	}
	for _, x := range in.Courses {
		add(x.Title)
	}
	for _, x := range in.Events {
		add(x.Title + " · " + x.StartsAt.Format("02.01.2006 15:04"))
	}
	for _, x := range in.Vacancies {
		add(x.Title + " · " + x.Company)
	}
	switch {
	case dryRun:
		rep.Hint = "Проверка без сохранения. Чтобы загрузить, отправьте файл без dry_run."
	case len(rep.Errors) > 0 && !skipInvalid:
		rep.Hint = "В файле есть ошибки — ничего не сохранено. Исправьте строки или добавьте skip_invalid=true, чтобы загрузить только корректные."
	default:
		if rep.Import, err = s.Import(ctx, in); err != nil {
			return nil, err
		}
		rep.Saved = true
		metrics.CatalogCSV.Inc(kind)
		if len(rep.Import.UnknownSkills) > 0 {
			rep.Hint = "Некоторые навыки не найдены в справочнике — добавьте их или синонимы (см. unknown_skills и skill_suggestions)."
		}
	}
	return rep, nil
}

// CSVTemplate — шаблон таблицы для вида каталога.
func CSVTemplate(kind string) (string, error) { return csvimport.Template(kind) }
