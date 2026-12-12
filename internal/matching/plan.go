package matching

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
)

// Candidate — роль-кандидат со всеми «заземлёнными» элементами каталога, из которых можно строить план.
type Candidate struct {
	Pick      Pick
	Courses   []CourseRec
	Events    []*domain.Event
	Vacancies []VacancyRec
}

// BuildCandidates готовит до n кандидатов с курсами, мероприятиями и вакансиями.
func BuildCandidates(cat *Catalog, p *domain.StudentProfile, skills map[string]float64, n int, semantic map[string]float64) []Candidate {
	ranked := RankRolesWith(cat, p, skills, semantic)
	picks := SelectDiverse(ranked, n, append(append([]string(nil), p.DislikedRole...), DislikedRoleIDs(p.Ratings)...))
	out := make([]Candidate, 0, len(picks))
	for _, pk := range picks {
		out = append(out, Candidate{
			Pick:      pk,
			Courses:   PickCoursesFor(cat, pk.Gaps, p, 4),
			Events:    PickEvents(cat, pk.RoleID, pk.Gaps, 120*24*time.Hour, 2, p),
			Vacancies: PickVacancies(cat, pk.RoleID, skills, p, 2),
		})
	}
	return out
}

var kindTitles = map[domain.TrajectoryKind]string{
	domain.TrajectoryNearest:     "Ближайший шаг",
	domain.TrajectoryGrowth:      "Траектория роста",
	domain.TrajectoryAlternative: "Альтернативный путь",
}

func KindTitle(k domain.TrajectoryKind) string { return kindTitles[k] }

// WeeksFor переводит часы курса в недели с учётом недельной нагрузки студента.
func WeeksFor(hours, weeklyHours int) int {
	if weeklyHours <= 0 {
		weeklyHours = 6
	}
	w := int(math.Ceil(float64(hours) / float64(weeklyHours)))
	if w < 1 {
		w = 1
	}
	return w
}

func weekOf(t time.Time) int {
	d := time.Until(t)
	if d < 0 {
		return 0
	}
	return int(d.Hours()/24/7) + 1
}

// RuleBasedPlan строит траекторию без LLM: детерминированно и полностью из каталога.
func RuleBasedPlan(cat *Catalog, c Candidate, p *domain.StudentProfile) domain.Trajectory {
	r := c.Pick.Role
	t := domain.Trajectory{
		RoleID:     r.ID,
		RoleTitle:  r.Title,
		Kind:       c.Pick.Kind,
		Title:      fmt.Sprintf("%s: %s", KindTitle(c.Pick.Kind), r.Title),
		MatchScore: c.Pick.Score,
		Breakdown:  c.Pick.Breakdown,
		Gaps:       c.Pick.Gaps,
		Status:     "proposed",
		Source:     "rules",
	}
	t.Summary = DefaultSummary(cat, c)
	t.Rationale = DefaultRationale(c)
	switch hook, skill := PersonalHook(cat, r, p); {
	case hook != "" && skill != "":
		t.Rationale = "Из твоего рассказа: «" + hook + "» — в этой роли пригодится то же умение: " + skill + ". " + t.Rationale
	case hook != "":
		t.Rationale = "Из твоего рассказа: «" + hook + "» — это близко к задачам роли. " + t.Rationale
	}

	week := 1
	order := 1
	add := func(st domain.TrajectoryStep) {
		st.Order = order
		order++
		t.Steps = append(t.Steps, st)
	}
	add(domain.TrajectoryStep{
		Kind: domain.StepAction, Title: "Примерить роль в диалоге",
		Description: fmt.Sprintf("Пройди симуляцию рабочего дня «%s» в ассистенте и отметь, что понравилось, а что нет.", r.Title),
		WeekFrom:    1, WeekTo: 1,
	})
	for _, e := range c.Events {
		w := weekOf(e.StartsAt)
		add(domain.TrajectoryStep{
			Kind: domain.StepEvent, RefID: e.ID, Title: e.Title, Skills: e.Skills,
			Description: fmt.Sprintf("%s с экспертом: %s (%s). Подготовь 2–3 вопроса о реальной работе.", eventKindRu(e.Kind), e.ExpertName, e.ExpertPosition),
			WeekFrom:    w, WeekTo: w,
		})
	}
	for _, cr := range c.Courses {
		weeks := WeeksFor(cr.Hours, p.WeeklyHours)
		names := make([]string, 0, len(cr.Covers))
		for _, s := range cr.Covers {
			names = append(names, cat.SkillName(s))
		}
		add(domain.TrajectoryStep{
			Kind: domain.StepCourse, RefID: cr.ID, Title: cr.Title, Skills: cr.Covers,
			Description: fmt.Sprintf("Закрывает разрыв: %s. Около %d ч.", strings.Join(names, ", "), cr.Hours),
			WeekFrom:    week, WeekTo: week + weeks - 1,
		})
		week += weeks
	}
	add(domain.TrajectoryStep{
		Kind: domain.StepAction, Title: "Мини-проект в портфолио",
		Description: fmt.Sprintf("Сделай небольшой проект, типичный для роли «%s», и выложи результат — это главный аргумент на стажировке.", r.Title),
		WeekFrom:    week, WeekTo: week + 2,
	})
	week += 3
	for _, v := range c.Vacancies {
		add(domain.TrajectoryStep{
			Kind: domain.StepVacancy, RefID: v.ID, Title: fmt.Sprintf("%s — %s", v.Title, v.Company),
			Description: fmt.Sprintf("Откликнуться: твой профиль уже покрывает ~%d%% требований.", int(math.Min(v.Coverage, 1)*100)),
			WeekFrom:    week, WeekTo: week + 1,
		})
	}
	// мероприятия привязаны к датам и могут оказаться позже курсов — показываем шаги в порядке недель
	sort.SliceStable(t.Steps, func(i, j int) bool { return t.Steps[i].WeekFrom < t.Steps[j].WeekFrom })
	for i := range t.Steps {
		t.Steps[i].Order = i + 1
	}
	return t
}

func DefaultSummary(cat *Catalog, c Candidate) string {
	r := c.Pick.Role
	var gaps []string
	for i, g := range c.Pick.Gaps {
		if i == 3 {
			break
		}
		gaps = append(gaps, cat.SkillName(g.Skill))
	}
	s := fmt.Sprintf("%s — соответствие %d%%.", r.Title, int(c.Pick.Score*100))
	if len(gaps) > 0 {
		s += " Главное, что предстоит прокачать: " + strings.Join(gaps, ", ") + "."
	}
	return s
}

func DefaultRationale(c Candidate) string {
	var parts []string
	if mi := c.Pick.Matched["interests"]; len(mi) > 0 {
		parts = append(parts, "совпадает с твоими интересами ("+strings.Join(uniq(mi), ", ")+")")
	}
	if mv := c.Pick.Matched["values"]; len(mv) > 0 {
		parts = append(parts, "отвечает тому, что для тебя важно ("+strings.Join(uniq(mv), ", ")+")")
	}
	if len(c.Pick.Strengths) > 0 {
		parts = append(parts, "опирается на твои сильные стороны ("+strings.Join(c.Pick.Strengths, ", ")+")")
	}
	if len(parts) == 0 {
		return "Роль подобрана по общему профилю — уточни интересы в диалоге, чтобы рекомендация стала точнее."
	}
	return "Эта роль " + strings.Join(parts, "; ") + "."
}

func eventKindRu(k string) string {
	switch k {
	case "masterclass":
		return "Мастер-класс"
	case "webinar":
		return "Вебинар"
	case "hackathon":
		return "Хакатон"
	case "excursion":
		return "Экскурсия в компанию"
	default:
		return "Встреча"
	}
}

func uniq(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}
