package service

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
)

// Сравнение 2–3 ролей рядом: насколько каждая подходит студенту, чего не хватает,
// сколько времени займёт подготовка по курсам каталога, деньги, спрос, ближайшие события.
// Всё считается тем же движком, что подбор ролей и траектории, — цифры совпадают с остальным API.

const (
	compareMin = 2
	compareMax = 3
)

// CompareSkill — строка матрицы навыков: уровень студента и требование каждой роли.
type CompareSkill struct {
	Skill    string             `json:"skill"`
	Name     string             `json:"name"`
	Soft     bool               `json:"soft"`
	Current  float64            `json:"current"`
	Required map[string]float64 `json:"required"` // role_id → требуемый уровень; нет ключа — роли навык не нужен
	SharedBy int                `json:"shared_by"`
}

// CompareCourse — курс из плана подготовки к роли.
type CompareCourse struct {
	ID     string   `json:"id"`
	Title  string   `json:"title"`
	Hours  int      `json:"hours"`
	Covers []string `json:"covers"` // названия навыков-разрывов, которые он закрывает
}

// CompareRef — мероприятие или вакансия роли.
type CompareRef struct {
	ID       string     `json:"id"`
	Title    string     `json:"title"`
	Subtitle string     `json:"subtitle,omitempty"`
	StartsAt *time.Time `json:"starts_at,omitempty"`
}

// CompareRole — колонка сравнения.
type CompareRole struct {
	RoleID      string             `json:"role_id"`
	Title       string             `json:"title"`
	Area        string             `json:"area"`
	Description string             `json:"description"`
	Score       float64            `json:"score"`
	Rank        int                `json:"rank"` // место среди всех ролей каталога для этого студента
	Breakdown   map[string]float64 `json:"breakdown"`
	SalaryFrom  int                `json:"salary_from"`
	SalaryTo    int                `json:"salary_to"`
	Outlook     string             `json:"outlook"`
	EntryLevel  string             `json:"entry_level"`
	Interests   []string           `json:"matched_interests"`
	Values      []string           `json:"matched_values"`
	Strengths   []string           `json:"strengths"`
	Gaps        []domain.SkillGap  `json:"gaps"`
	// Readiness — доля требований роли, которые студент уже закрывает (0..1, с учётом весов).
	Readiness     float64         `json:"readiness"`
	Courses       []CompareCourse `json:"courses"`
	CourseHours   int             `json:"course_hours"`
	WeeksToReady  int             `json:"weeks_to_ready"`  // при недельной нагрузке студента; 0 — разрывов нет
	UncoveredGaps []string        `json:"uncovered_gaps"`  // разрывы, под которые в каталоге нет курса
	Vacancies     int             `json:"vacancies_count"` // активные стажировки и junior-вакансии
	TopVacancies  []CompareRef    `json:"top_vacancies"`
	Events        []CompareRef    `json:"events"`
	Disliked      bool            `json:"disliked,omitempty"`
}

// CompareHighlight — короткий вывод по одному измерению: какая роль впереди и почему.
type CompareHighlight struct {
	Aspect string `json:"aspect"` // fit | speed | salary | demand | shared
	RoleID string `json:"role_id,omitempty"`
	Text   string `json:"text"`
}

// RoleComparison — результат сравнения.
type RoleComparison struct {
	Roles        []CompareRole      `json:"roles"`
	Skills       []CompareSkill     `json:"skills"`
	SharedGaps   []string           `json:"shared_gaps"` // разрывы, общие для всех ролей: их прокачка полезна при любом выборе
	SharedCourse []CompareCourse    `json:"shared_courses"`
	Highlights   []CompareHighlight `json:"highlights"`
	WeeklyHours  int                `json:"weekly_hours"`
	Completeness float64            `json:"profile_completeness"`
	Note         string             `json:"note,omitempty"`
}

// CompareRoles сравнивает роли для студента. Без roleIDs берутся 3 самые подходящие роли
// разных направлений (как для траекторий).
func (s *Service) CompareRoles(ctx context.Context, userID string, roleIDs []string) (*RoleComparison, error) {
	cat, p, skills, _, err := s.studentContext(ctx, userID)
	if err != nil {
		return nil, err
	}
	ranked := matching.RankRolesWith(cat, p, skills, s.roleAffinity(ctx, cat, p, ""))
	ids, err := resolveCompareIDs(cat, ranked, p, roleIDs)
	if err != nil {
		return nil, err
	}
	return buildComparison(cat, p, skills, ranked, ids), nil
}

func resolveCompareIDs(cat *matching.Catalog, ranked []matching.RoleMatch, p *domain.StudentProfile, roleIDs []string) ([]string, error) {
	var ids []string
	seen := map[string]bool{}
	for _, raw := range roleIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		if cat.Role(id) == nil {
			return nil, fmt.Errorf("%w: роль %q не найдена в каталоге", domain.ErrValidation, id)
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) > compareMax {
		return nil, fmt.Errorf("%w: сравнивать можно от %d до %d ролей", domain.ErrValidation, compareMin, compareMax)
	}
	if len(ids) == 0 {
		picks := matching.SelectDiverse(ranked, compareMax, append(append([]string(nil), p.DislikedRole...), matching.DislikedRoleIDs(p.Ratings)...))
		sort.SliceStable(picks, func(a, b int) bool { return picks[a].Score > picks[b].Score })
		for _, pk := range picks {
			ids = append(ids, pk.RoleID)
		}
	}
	// одна роль — дополняем самой подходящей из других, чтобы было с чем сравнить
	for _, m := range ranked {
		if len(ids) >= compareMin {
			break
		}
		if !contains(ids, m.RoleID) && !contains(p.DislikedRole, m.RoleID) {
			ids = append(ids, m.RoleID)
		}
	}
	if len(ids) < compareMin {
		return nil, fmt.Errorf("%w: в каталоге недостаточно ролей для сравнения", domain.ErrValidation)
	}
	return ids, nil
}

func buildComparison(cat *matching.Catalog, p *domain.StudentProfile, skills map[string]float64, ranked []matching.RoleMatch, ids []string) *RoleComparison {
	rankOf := map[string]int{}
	byID := map[string]matching.RoleMatch{}
	for i, m := range ranked {
		rankOf[m.RoleID] = i + 1
		byID[m.RoleID] = m
	}
	weekly := p.WeeklyHours
	if weekly <= 0 {
		weekly = 6
	}
	res := &RoleComparison{WeeklyHours: weekly, Completeness: p.Completeness,
		Skills: []CompareSkill{}, SharedGaps: []string{}, SharedCourse: []CompareCourse{}, Highlights: []CompareHighlight{}}
	if p.WeeklyHours <= 0 {
		res.Note = "Сроки посчитаны из расчёта 6 часов в неделю — скажи, сколько времени готов уделять, и они станут точнее."
	}
	if p.Completeness < 0.3 {
		res.Note = strings.TrimSpace("Профиль пока заполнен слабо, поэтому соответствие приблизительное. " + res.Note)
	}

	matrix := map[string]*CompareSkill{}
	var order []string
	gapCount := map[string]int{}
	var allGaps []domain.SkillGap
	for _, id := range ids {
		m := byID[id]
		r := cat.Role(id)
		col := CompareRole{RoleID: id, Title: r.Title, Area: r.Area, Description: r.Description, Score: m.Score, Rank: rankOf[id],
			Breakdown: m.Breakdown, SalaryFrom: r.SalaryFrom, SalaryTo: r.SalaryTo, Outlook: r.Outlook, EntryLevel: r.EntryLevel,
			Interests: nonEmpty(m.Matched["interests"]), Values: nonEmpty(m.Matched["values"]), Strengths: nonEmpty(m.Strengths), Gaps: nonEmpty(m.Gaps),
			Courses: []CompareCourse{}, UncoveredGaps: []string{}, TopVacancies: []CompareRef{}, Events: []CompareRef{},
			Disliked: contains(p.DislikedRole, id)}

		var have, total float64
		for _, rs := range r.Skills {
			w := rs.Weight
			if w <= 0 {
				w = 0.5
			}
			total += w
			if rs.Level > 0 {
				have += w * math.Min(skills[rs.Skill]/rs.Level, 1)
			} else {
				have += w
			}
			cs, ok := matrix[rs.Skill]
			if !ok {
				cs = &CompareSkill{Skill: rs.Skill, Name: cat.SkillName(rs.Skill), Soft: cat.IsSoft(rs.Skill),
					Current: math.Round(skills[rs.Skill]*10) / 10, Required: map[string]float64{}}
				matrix[rs.Skill] = cs
				order = append(order, rs.Skill)
			}
			cs.Required[id] = rs.Level
			cs.SharedBy++
		}
		if total > 0 {
			col.Readiness = math.Round(have/total*100) / 100
		}

		covered := map[string]bool{}
		for _, c := range matching.PickCoursesFor(cat, m.Gaps, p, 6) {
			cc := CompareCourse{ID: c.ID, Title: c.Title, Hours: c.Hours}
			for _, sk := range c.Covers {
				cc.Covers = append(cc.Covers, cat.SkillName(sk))
				covered[sk] = true
			}
			col.Courses = append(col.Courses, cc)
			col.CourseHours += c.Hours
		}
		for _, g := range m.Gaps {
			gapCount[g.Skill]++
			allGaps = append(allGaps, g)
			if !covered[g.Skill] {
				col.UncoveredGaps = append(col.UncoveredGaps, g.Name)
			}
		}
		if col.CourseHours > 0 {
			col.WeeksToReady = matching.WeeksFor(col.CourseHours, weekly)
		}

		for _, v := range cat.Vacancies {
			if v.RoleID == id {
				col.Vacancies++
			}
		}
		for _, v := range matching.PickVacancies(cat, id, skills, p, 2) {
			col.TopVacancies = append(col.TopVacancies, CompareRef{ID: v.ID, Title: v.Title, Subtitle: v.Company})
		}
		for _, e := range matching.PickEvents(cat, id, m.Gaps, 60*24*time.Hour, 2, p.Ratings) {
			at := e.StartsAt
			col.Events = append(col.Events, CompareRef{ID: e.ID, Title: e.Title, Subtitle: e.ExpertName, StartsAt: &at})
		}
		res.Roles = append(res.Roles, col)
	}

	// самая подходящая роль — первой колонкой (так же читаются и выводы)
	sort.SliceStable(res.Roles, func(a, b int) bool { return res.Roles[a].Score > res.Roles[b].Score })

	// матрица: сначала общие для всех ролей навыки, потом по важности разрыва
	for _, sk := range order {
		res.Skills = append(res.Skills, *matrix[sk])
	}
	sort.SliceStable(res.Skills, func(a, b int) bool {
		if res.Skills[a].SharedBy != res.Skills[b].SharedBy {
			return res.Skills[a].SharedBy > res.Skills[b].SharedBy
		}
		return maxReq(res.Skills[a])-res.Skills[a].Current > maxReq(res.Skills[b])-res.Skills[b].Current
	})

	// общий фундамент: разрывы, которые есть у всех сравниваемых ролей
	var shared []domain.SkillGap
	sharedSeen := map[string]bool{}
	for _, g := range allGaps {
		if gapCount[g.Skill] == len(ids) && !sharedSeen[g.Skill] {
			sharedSeen[g.Skill] = true
			res.SharedGaps = append(res.SharedGaps, g.Name)
			shared = append(shared, g)
		}
	}
	for _, c := range matching.PickCoursesFor(cat, shared, p, 2) {
		cc := CompareCourse{ID: c.ID, Title: c.Title, Hours: c.Hours}
		for _, sk := range c.Covers {
			cc.Covers = append(cc.Covers, cat.SkillName(sk))
		}
		res.SharedCourse = append(res.SharedCourse, cc)
	}
	res.Highlights = compareHighlights(res)
	return res
}

func maxReq(cs CompareSkill) float64 {
	m := 0.0
	for _, v := range cs.Required {
		m = math.Max(m, v)
	}
	return m
}

// compareHighlights — по одному выводу на измерение; если роли равны, вывод не делается.
func compareHighlights(c *RoleComparison) []CompareHighlight {
	out := []CompareHighlight{}
	best := func(val func(CompareRole) float64, higher bool) (int, bool) {
		bi := 0
		for i := range c.Roles {
			if (higher && val(c.Roles[i]) > val(c.Roles[bi])) || (!higher && val(c.Roles[i]) < val(c.Roles[bi])) {
				bi = i
			}
		}
		for i := range c.Roles {
			if i != bi && val(c.Roles[i]) == val(c.Roles[bi]) {
				return bi, false // ничья
			}
		}
		return bi, true
	}
	if i, ok := best(func(r CompareRole) float64 { return r.Score }, true); ok {
		r := c.Roles[i]
		text := fmt.Sprintf("Больше всего тебе подходит «%s» — %d%%", r.Title, pct(r.Score))
		if len(r.Interests) > 0 {
			text += ": совпадают интересы (" + strings.Join(r.Interests, ", ") + ")"
		}
		out = append(out, CompareHighlight{Aspect: "fit", RoleID: r.RoleID, Text: text + "."})
	}
	if i, ok := best(func(r CompareRole) float64 { return float64(r.WeeksToReady) }, false); ok {
		r := c.Roles[i]
		text := fmt.Sprintf("Быстрее всего подготовиться к «%s»", r.Title)
		if r.WeeksToReady == 0 {
			text += ": по требованиям ты уже готов — можно сразу пробовать стажировки."
		} else {
			text += fmt.Sprintf(": около %d нед. курсов при %d ч в неделю.", r.WeeksToReady, c.WeeklyHours)
		}
		out = append(out, CompareHighlight{Aspect: "speed", RoleID: r.RoleID, Text: text})
	}
	if i, ok := best(func(r CompareRole) float64 { return float64(r.SalaryFrom + r.SalaryTo) }, true); ok && c.Roles[i].SalaryTo > 0 {
		r := c.Roles[i]
		out = append(out, CompareHighlight{Aspect: "salary", RoleID: r.RoleID,
			Text: fmt.Sprintf("Выше стартовый доход у «%s»: %s.", r.Title, salaryRange(r.SalaryFrom, r.SalaryTo))})
	}
	if i, ok := best(func(r CompareRole) float64 { return float64(r.Vacancies) }, true); ok && c.Roles[i].Vacancies > 0 {
		r := c.Roles[i]
		out = append(out, CompareHighlight{Aspect: "demand", RoleID: r.RoleID,
			Text: fmt.Sprintf("Больше всего стажировок и junior-вакансий на платформе у «%s» — %d.", r.Title, r.Vacancies)})
	}
	if len(c.SharedGaps) > 0 {
		out = append(out, CompareHighlight{Aspect: "shared",
			Text: "Общее для всех вариантов — " + strings.Join(c.SharedGaps, ", ") + ": это можно качать уже сейчас, не делая окончательный выбор."})
	}
	return out
}

func nonEmpty[T any](xs []T) []T {
	if xs == nil {
		return []T{}
	}
	return xs
}

func pct(f float64) int { return int(math.Round(f * 100)) }

func salaryRange(from, to int) string {
	k := func(v int) string { return fmt.Sprintf("%d тыс. ₽", v/1000) }
	switch {
	case from > 0 && to > 0:
		return fmt.Sprintf("%d–%s", from/1000, k(to))
	case to > 0:
		return "до " + k(to)
	case from > 0:
		return "от " + k(from)
	}
	return "нет данных"
}

// ComparisonText — сравнение обычным текстом (ответ в чате без LLM и выгрузка).
func ComparisonText(c *RoleComparison) string {
	var b strings.Builder
	titles := make([]string, len(c.Roles))
	for i, r := range c.Roles {
		titles[i] = "«" + r.Title + "»"
	}
	list := titles[len(titles)-1]
	if len(titles) > 1 {
		list = strings.Join(titles[:len(titles)-1], ", ") + " и " + list
	}
	b.WriteString("Сравнил " + list + " — под твой профиль.\n")
	for _, r := range c.Roles {
		b.WriteString(fmt.Sprintf("\n%s — соответствие %d%%", r.Title, pct(r.Score)))
		if r.Disliked {
			b.WriteString(" (ты говорил, что это не твоё)")
		}
		b.WriteString("\n")
		b.WriteString(fmt.Sprintf("• Уже закрываешь %d%% требований", pct(r.Readiness)))
		if len(r.Strengths) > 0 {
			b.WriteString(": " + strings.Join(r.Strengths[:min(3, len(r.Strengths))], ", "))
		}
		b.WriteString("\n")
		if len(r.Gaps) > 0 {
			names := make([]string, 0, 3)
			for _, g := range r.Gaps[:min(3, len(r.Gaps))] {
				names = append(names, g.Name)
			}
			b.WriteString("• Подтянуть: " + strings.Join(names, ", "))
			if r.WeeksToReady > 0 {
				b.WriteString(fmt.Sprintf(" — около %d нед. по курсам платформы (%d ч)", r.WeeksToReady, r.CourseHours))
			}
			b.WriteString("\n")
		}
		b.WriteString("• Доход на старте: " + salaryRange(r.SalaryFrom, r.SalaryTo))
		if r.Vacancies > 0 {
			b.WriteString(fmt.Sprintf("; стажировок и вакансий на платформе: %d", r.Vacancies))
		}
		b.WriteString("\n")
		if r.Outlook != "" {
			b.WriteString("• Рынок: " + r.Outlook + "\n")
		}
	}
	if len(c.Highlights) > 0 {
		b.WriteString("\nКоротко:\n")
		for _, h := range c.Highlights {
			b.WriteString("• " + h.Text + "\n")
		}
	}
	if c.Note != "" {
		b.WriteString("\n" + c.Note + "\n")
	}
	b.WriteString("\nЧто для тебя важнее — интерес, скорость входа или доход? От этого зависит, какую траекторию собрать первой.")
	return b.String()
}

// comparisonBlock — сравнение для системного промпта: LLM опирается на посчитанные цифры, а не придумывает свои.
func comparisonBlock(c *RoleComparison) string {
	return "\n\nСТУДЕНТ ПРОСИТ СРАВНИТЬ РОЛИ. Ниже — расчёт движка по каталогу платформы. Опирайся только на эти цифры и факты, " +
		"не придумывай зарплаты, сроки, курсы и вакансии. Сравни роли по-человечески и кратко (не таблицей), назови, какая лучше " +
		"по интересам, по скорости входа и по доходу, упомяни общий фундамент, если он есть, и в конце спроси, что студенту важнее.\n" +
		ComparisonText(c)
}

// ---------- распознавание просьбы сравнить в диалоге ----------

// CompareStartPhrase — подсказка-кнопка в чате.
const CompareStartPhrase = "Сравни подходящие мне роли"

var (
	compareVerbs   = []string{"сравни", "сравнить", "сравнение", "сравним", "чем отлича", "в чём разниц", "в чем разниц", "какая разница", "разница между"}
	compareChoice  = []string{"что лучше", "что выбрать", "какую выбрать", "кем лучше", "куда лучше", "что мне подойдёт больше", "что мне подойдет больше"}
	compareGeneric = []string{"подходящ", "мои роли", "эти роли", "эти профессии", "эти варианты", "мои варианты", "топ", "профессии", "роли", "варианты"}
)

// compareRequest распознаёт просьбу сравнить роли и возвращает их id (может быть пусто — тогда сравниваются
// лучшие роли студента). ok=false — это не просьба о сравнении.
func compareRequest(cat *matching.Catalog, text string) (ids []string, ok bool) {
	t := strings.ToLower(text)
	if containsAny(t, []string{"не сравн", "не надо сравн", "не нужно сравн"}) {
		return nil, false
	}
	for _, r := range cat.Roles {
		if roleMentioned(t, r.Title) {
			ids = append(ids, r.ID)
		}
	}
	verb := containsAny(t, compareVerbs)
	choice := containsAny(t, compareChoice) && strings.Contains(t, " или ")
	switch {
	case (verb || choice) && len(ids) >= 2:
		return ids[:min(compareMax, len(ids))], true
	case verb && len(ids) == 1:
		return ids, true
	case verb && containsAny(t, compareGeneric):
		return nil, true
	}
	return nil, false
}
