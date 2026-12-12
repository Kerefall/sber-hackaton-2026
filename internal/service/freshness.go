package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
	"github.com/pulse/career-assistant/internal/storage"
)

const vacancyOldAfter = 60 * 24 * time.Hour

// stepStale — почему шаг со ссылкой на каталог устарел: past (мероприятие прошло),
// unavailable (курс снят), closed (вакансия закрыта); "" — шаг актуален или уже завершён.
func stepStale(cat *matching.Catalog, st *domain.TrajectoryStep) string {
	if st.Status == "done" || st.Status == "skipped" || st.RefID == "" {
		return ""
	}
	switch st.Kind {
	case domain.StepCourse:
		if cat.Course(st.RefID) == nil {
			return "unavailable"
		}
	case domain.StepEvent:
		if cat.Event(st.RefID) == nil {
			return "past"
		}
	case domain.StepVacancy:
		if cat.Vacancy(st.RefID) == nil {
			return "closed"
		}
	}
	return ""
}

var staleWords = map[string]string{
	"past": "мероприятие уже прошло", "unavailable": "курс больше не доступен", "closed": "вакансия закрыта",
	"deleted": "элемент удалён из каталога", "inactive": "элемент снят с публикации",
}

func overlap(a, b []string) int {
	n := 0
	for _, x := range a {
		for _, y := range b {
			if x == y {
				n++
				break
			}
		}
	}
	return n
}

// replacementFor подбирает замену устаревшему шагу: курс с теми же навыками, ближайшее мероприятие
// по роли или навыкам, открытую вакансию той же роли. Не предлагает то, что уже есть в плане или что студент отверг.
func replacementFor(cat *matching.Catalog, t *domain.Trajectory, st *domain.TrajectoryStep, ratings *matching.Prefs, weeklyHours int, now time.Time) *domain.TrajectoryStep {
	used := map[string]bool{}
	for _, x := range t.Steps {
		used[x.RefID] = true
	}
	start := t.CreatedAt
	if t.StartedAt != nil {
		start = *t.StartedAt
	}
	rep := *st
	switch st.Kind {
	case domain.StepCourse:
		var best *domain.Course
		bestScore := 0.0
		for i := range cat.Courses {
			c := &cat.Courses[i]
			if used[c.ID] || matching.PersonalSign(ratings, "course", c.ID) < 0 {
				continue
			}
			var ids []string
			for _, cs := range c.Skills {
				ids = append(ids, cs.Skill)
			}
			score := 0.0
			for _, sk := range ids {
				if overlap([]string{sk}, st.Skills) > 0 {
					if cat.IsSoft(sk) {
						score += 0.4 // совпадение по профессиональному навыку важнее
					} else {
						score++
					}
				}
			}
			if score == 0 {
				continue
			}
			if q, ok := cat.Rating("course", c.ID).Quality(); ok {
				score += q * 0.5
			}
			score -= float64(c.DurationHours) / 1000 // при равенстве — короче
			if best == nil || score > bestScore {
				best, bestScore = c, score
			}
		}
		if best == nil {
			return nil
		}
		var names, ids []string
		for _, cs := range best.Skills {
			if overlap([]string{cs.Skill}, st.Skills) > 0 {
				names = append(names, cat.SkillName(cs.Skill))
				ids = append(ids, cs.Skill)
			}
		}
		rep.RefID, rep.Title, rep.Skills = best.ID, best.Title, ids
		rep.Description = fmt.Sprintf("Замена снятого курса «%s». Закрывает разрыв: %s. Около %d ч.", st.Title, strings.Join(names, ", "), best.DurationHours)
		rep.WeekTo = rep.WeekFrom + matching.WeeksFor(best.DurationHours, weeklyHours) - 1
	case domain.StepEvent:
		var best *domain.Event
		bestScore := 0
		for i := range cat.Events {
			e := &cat.Events[i]
			if used[e.ID] || !e.StartsAt.After(now) || matching.PersonalSign(ratings, "event", e.ID) < 0 {
				continue
			}
			score := overlap(st.Skills, e.Skills)
			for _, rid := range e.RoleIDs {
				if rid == t.RoleID {
					score += 2
				}
			}
			// при равном счёте — ближайшее (события в каталоге отсортированы по дате)
			if score > bestScore {
				best, bestScore = e, score
			}
		}
		if best == nil {
			return nil
		}
		rep.RefID, rep.Title, rep.Skills = best.ID, best.Title, best.Skills
		rep.Description = fmt.Sprintf("Вместо прошедшего «%s». Эксперт: %s (%s). Подготовь 2–3 вопроса о реальной работе.", st.Title, best.ExpertName, best.ExpertPosition)
		w := int(best.StartsAt.Sub(start).Hours()/24/7) + 1
		rep.WeekFrom, rep.WeekTo = max(w, 1), max(w, 1)
	case domain.StepVacancy:
		var best *domain.Vacancy
		bestScore := 0
		for i := range cat.Vacancies {
			v := &cat.Vacancies[i]
			if used[v.ID] || matching.PersonalSign(ratings, "vacancy", v.ID) < 0 {
				continue
			}
			var ids []string
			for _, rs := range v.Skills {
				ids = append(ids, rs.Skill)
			}
			score := overlap(st.Skills, ids)
			if v.RoleID != "" && v.RoleID == t.RoleID {
				score += 3
			}
			if score > bestScore {
				best, bestScore = v, score
			}
		}
		if best == nil {
			return nil
		}
		var ids []string
		for _, rs := range best.Skills {
			ids = append(ids, rs.Skill)
		}
		rep.RefID, rep.Title, rep.Skills = best.ID, fmt.Sprintf("%s — %s", best.Title, best.Company), ids
		rep.Description = fmt.Sprintf("Вместо закрытой вакансии «%s» — открытая по той же роли. Посмотри, чего не хватает, через разбор вакансии.", st.Title)
	default:
		return nil
	}
	return &rep
}

// StaleStepView — устаревший шаг траектории и предлагаемая замена.
type StaleStepView struct {
	StepID      string                 `json:"step_id"`
	Order       int                    `json:"order"`
	Kind        domain.StepKind        `json:"kind"`
	Title       string                 `json:"title"`
	Reason      string                 `json:"reason"`
	ReasonText  string                 `json:"reason_text"`
	Replacement *domain.TrajectoryStep `json:"replacement,omitempty"` // nil — замены нет, шаг можно пропустить
	Applied     string                 `json:"applied,omitempty"`     // replaced | skipped (после обновления)
}

// RefreshResult — итог обновления траектории.
type RefreshResult struct {
	Trajectory *domain.Trajectory `json:"trajectory"`
	Stale      []StaleStepView    `json:"stale"`
	Replaced   int                `json:"replaced"`
	Skipped    int                `json:"skipped"`
	Message    string             `json:"message"`
}

func (s *Service) staleViews(ctx context.Context, userID string, t *domain.Trajectory, cat *matching.Catalog) ([]StaleStepView, error) {
	// ratings заполняются только в контексте подбора: отвергнутое студентом не предлагаем в замену
	_, p, _, _, err := s.studentContext(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := []StaleStepView{}
	now := time.Now()
	for i := range t.Steps {
		st := &t.Steps[i]
		reason := stepStale(cat, st)
		if reason == "" {
			continue
		}
		out = append(out, StaleStepView{StepID: st.ID, Order: st.Order, Kind: st.Kind, Title: st.Title, Reason: reason,
			ReasonText: staleWords[reason], Replacement: replacementFor(cat, t, st, p.Ratings, p.WeeklyHours, now)})
	}
	return out, nil
}

// StaleSteps — какие шаги траектории устарели и чем их заменить (без изменений).
func (s *Service) StaleSteps(ctx context.Context, userID, trajID string) ([]StaleStepView, error) {
	t, err := s.GetTrajectory(ctx, userID, domain.RoleStudent, trajID)
	if err != nil {
		return nil, err
	}
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	return s.staleViews(ctx, userID, t, cat)
}

// RefreshTrajectory заменяет устаревшие шаги актуальными; шаги без замены (например, прошедшее мероприятие,
// похожих на которое нет) помечаются пропущенными. Пройденные шаги не трогаются.
func (s *Service) RefreshTrajectory(ctx context.Context, userID, trajID string) (*RefreshResult, error) {
	t, err := s.GetTrajectory(ctx, userID, domain.RoleStudent, trajID)
	if err != nil {
		return nil, err
	}
	if t.Status == "archived" || t.Status == "completed" {
		return nil, fmt.Errorf("%w: обновлять можно только предложенную или активную траекторию", domain.ErrConflict)
	}
	if !s.allowWrite(ctx, userID) {
		return nil, domain.ErrRateLimited
	}
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	views, err := s.staleViews(ctx, userID, t, cat)
	if err != nil {
		return nil, err
	}
	res := &RefreshResult{Stale: views}
	for i := range views {
		v := &views[i]
		if v.Replacement != nil {
			if err := s.store.ReplaceStepRef(ctx, v.Replacement); err != nil {
				return nil, err
			}
			v.Applied = "replaced"
			res.Replaced++
			continue
		}
		if err := s.store.UpdateStepStatus(ctx, v.StepID, "skipped"); err != nil {
			return nil, err
		}
		v.Applied = "skipped"
		res.Skipped++
	}
	if res.Trajectory, err = s.GetTrajectory(ctx, userID, domain.RoleStudent, trajID); err != nil {
		return nil, err
	}
	switch {
	case len(views) == 0:
		res.Message = "Все шаги плана актуальны — менять ничего не нужно."
	case res.Skipped == 0:
		res.Message = fmt.Sprintf("Обновили %d %s: устаревшее заменили актуальным из каталога.", res.Replaced, plural(res.Replaced, "шаг", "шага", "шагов"))
	default:
		res.Message = fmt.Sprintf("Заменили %d, пропустили %d — для них пока нет похожих курсов, встреч или вакансий.", res.Replaced, res.Skipped)
	}
	return res, nil
}

// ---------- Отчёт для администратора ----------

type StaleRefReport struct {
	Kind        string                 `json:"kind"`
	RefID       string                 `json:"ref_id,omitempty"`
	Title       string                 `json:"title"`
	Reason      string                 `json:"reason"`
	Steps       int                    `json:"steps"`
	Students    int                    `json:"students"`
	Replacement *domain.TrajectoryStep `json:"suggested_replacement,omitempty"`
}

type CoverageGap struct {
	Kind  string `json:"kind"` // role_no_events | role_no_vacancies | skill_no_course
	ID    string `json:"id"`
	Title string `json:"title"`
}

type FreshnessReport struct {
	Age              *storage.CatalogAge `json:"age"`
	StaleSteps       int                 `json:"stale_steps"`
	StudentsAffected int                 `json:"students_affected"`
	StaleRefs        []StaleRefReport    `json:"stale_refs"`
	OldVacancies     []domain.Vacancy    `json:"old_vacancies"`
	Gaps             []CoverageGap       `json:"coverage_gaps"`
	Actions          []string            `json:"actions"`
	GeneratedAt      time.Time           `json:"generated_at"`
}

// CatalogFreshness — что в каталоге устарело, у скольких студентов это в планах и чем заменить.
func (s *Service) CatalogFreshness(ctx context.Context) (*FreshnessReport, error) {
	now := time.Now()
	cat, err := s.ReloadCatalog(ctx) // отчёт строится по свежему каталогу, а не по кэшу
	if err != nil {
		return nil, err
	}
	age, err := s.store.CatalogAge(ctx, now, vacancyOldAfter)
	if err != nil {
		return nil, err
	}
	stale, err := s.store.StaleSteps(ctx, 5000)
	if err != nil {
		return nil, err
	}
	old, err := s.store.OldVacancies(ctx, now.Add(-vacancyOldAfter), 20)
	if err != nil {
		return nil, err
	}
	rep := &FreshnessReport{Age: age, StaleSteps: len(stale), StaleRefs: []StaleRefReport{}, OldVacancies: old,
		Gaps: catalogGaps(cat), Actions: []string{}, GeneratedAt: now}
	if rep.OldVacancies == nil {
		rep.OldVacancies = []domain.Vacancy{}
	}
	students := map[string]bool{}
	byRef := map[string]*StaleRefReport{}
	refStudents := map[string]map[string]bool{}
	for _, x := range stale {
		students[x.UserID] = true
		key := x.Kind + ":" + x.RefID + ":" + x.Title
		r := byRef[key]
		if r == nil {
			r = &StaleRefReport{Kind: x.Kind, RefID: x.RefID, Title: x.Title, Reason: x.Reason}
			byRef[key] = r
			refStudents[key] = map[string]bool{}
			st := domain.TrajectoryStep{ID: x.StepID, TrajectoryID: x.TrajectoryID, Kind: domain.StepKind(x.Kind), RefID: x.RefID, Title: x.Title, Skills: x.Skills}
			r.Replacement = replacementFor(cat, &domain.Trajectory{RoleID: x.RoleID, CreatedAt: now}, &st, nil, 0, now)
			if r.Replacement != nil {
				r.Replacement.ID, r.Replacement.TrajectoryID = "", ""
			}
		}
		r.Steps++
		refStudents[key][x.UserID] = true
	}
	for k, r := range byRef {
		r.Students = len(refStudents[k])
		rep.StaleRefs = append(rep.StaleRefs, *r)
	}
	sort.Slice(rep.StaleRefs, func(i, j int) bool {
		if rep.StaleRefs[i].Steps != rep.StaleRefs[j].Steps {
			return rep.StaleRefs[i].Steps > rep.StaleRefs[j].Steps
		}
		return rep.StaleRefs[i].Title < rep.StaleRefs[j].Title
	})
	rep.StudentsAffected = len(students)

	if rep.StaleSteps > 0 {
		rep.Actions = append(rep.Actions, fmt.Sprintf("%d %s в планах ссылаются на устаревшее (%s: %d). Владельцы активных планов получат уведомление с кнопкой «Обновить план».",
			rep.StaleSteps, plural(rep.StaleSteps, "шаг", "шага", "шагов"), plural(rep.StudentsAffected, "студент", "студента", "студентов"), rep.StudentsAffected))
	}
	if age.EventsNext30d < 3 {
		rep.Actions = append(rep.Actions, fmt.Sprintf("На ближайшие 30 дней %d %s — запланируйте новые встречи с экспертами.",
			age.EventsNext30d, plural(age.EventsNext30d, "мероприятие", "мероприятия", "мероприятий")))
	}
	if age.VacanciesOld > 0 {
		rep.Actions = append(rep.Actions, fmt.Sprintf("%d %s опубликованы больше %d дней назад — проверьте, открыты ли они.",
			age.VacanciesOld, plural(age.VacanciesOld, "вакансия", "вакансии", "вакансий"), age.VacancyOldDays))
	}
	if age.CoursesStartPassed > 0 {
		rep.Actions = append(rep.Actions, fmt.Sprintf("У %d %s прошла дата старта набора — обновите дату или снимите курс.",
			age.CoursesStartPassed, plural(age.CoursesStartPassed, "курса", "курсов", "курсов")))
	}
	if n := countGaps(rep.Gaps, "skill_no_course"); n > 0 {
		rep.Actions = append(rep.Actions, fmt.Sprintf("Для %d %s, которых требуют роли, нет ни одного курса.", n, plural(n, "навыка", "навыков", "навыков")))
	}
	if n := countGaps(rep.Gaps, "role_no_vacancies"); n > 0 {
		rep.Actions = append(rep.Actions, fmt.Sprintf("Для %d %s нет открытых вакансий — студентам некуда откликнуться.", n, plural(n, "роли", "ролей", "ролей")))
	}
	if len(rep.Actions) == 0 {
		rep.Actions = append(rep.Actions, "Каталог в порядке: устаревших ссылок в планах нет.")
	}
	return rep, nil
}

func countGaps(gs []CoverageGap, kind string) int {
	n := 0
	for _, g := range gs {
		if g.Kind == kind {
			n++
		}
	}
	return n
}

// catalogGaps — роли без ближайших мероприятий и вакансий, требуемые навыки без курсов.
func catalogGaps(cat *matching.Catalog) []CoverageGap {
	out := []CoverageGap{}
	withEvent, withVacancy, withCourse := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, e := range cat.Events {
		for _, r := range e.RoleIDs {
			withEvent[r] = true
		}
	}
	for _, v := range cat.Vacancies {
		withVacancy[v.RoleID] = true
	}
	for _, c := range cat.Courses {
		for _, cs := range c.Skills {
			withCourse[cs.Skill] = true
		}
	}
	needed := map[string]bool{}
	for _, r := range cat.Roles {
		if !withEvent[r.ID] {
			out = append(out, CoverageGap{Kind: "role_no_events", ID: r.ID, Title: r.Title})
		}
		if !withVacancy[r.ID] {
			out = append(out, CoverageGap{Kind: "role_no_vacancies", ID: r.ID, Title: r.Title})
		}
		for _, rs := range r.Skills {
			if !cat.IsSoft(rs.Skill) {
				needed[rs.Skill] = true
			}
		}
	}
	var skills []string
	for sk := range needed {
		if !withCourse[sk] {
			skills = append(skills, sk)
		}
	}
	sort.Strings(skills)
	for _, sk := range skills {
		out = append(out, CoverageGap{Kind: "skill_no_course", ID: sk, Title: cat.SkillName(sk)})
	}
	return out
}
