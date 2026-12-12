package service

import (
	"fmt"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
	"github.com/pulse/career-assistant/internal/semantic"
)

// Контрольный вопрос кейса: «как ассистент поступит, если нужного элемента в каталоге нет».
// Ответ: честно говорит, что в каталоге платформы этого нет, не подставляет курсы и стажировки
// «со стороны», предлагает ближайшее из каталога (если есть) и самостоятельный шаг.

// CatalogGap — запрос студента, на который в каталоге нет подходящих элементов.
type CatalogGap struct {
	Kind   string   `json:"kind"`             // course | event | vacancy
	Skills []string `json:"skills,omitempty"` // о каких навыках спрашивал
	Text   string   `json:"text"`
}

var kindRu = map[string][2]string{ // [что ищем, во множественном]
	semantic.KindCourse:  {"материалов", "курсы и материалы"},
	semantic.KindEvent:   {"мероприятий", "мероприятия"},
	semantic.KindVacancy: {"стажировок и вакансий", "стажировки"},
}

// catalogGap проверяет прямой вопрос о курсах, мероприятиях или стажировках, на который catalogAnswer
// ничего не нашёл. Возвращает ответ правилами ("" — вопроса нет или в каталоге есть подходящее)
// и сам пробел для промпта и ответа API.
func catalogGap(cat *matching.Catalog, text string, ranked []matching.RoleMatch, now time.Time) (string, *CatalogGap) {
	want := requestedKind(text)
	if want == "" {
		return "", nil
	}
	skills := cat.FindSkillsInText(positiveText(text))
	names := make([]string, 0, len(skills))
	for _, s := range skills {
		names = append(names, "«"+cat.SkillName(s)+"»")
	}
	switch want {
	case semantic.KindCourse:
		var missing []string
		for i, s := range skills {
			if !hasCourse(cat, s) {
				missing = append(missing, names[i])
			}
		}
		if len(skills) == 0 || len(missing) == 0 {
			return "", nil // тема не распознана или материалы есть — отвечает поиск и модель
		}
		g := &CatalogGap{Kind: want, Skills: skills,
			Text: "В каталоге платформы сейчас нет материалов по " + strings.Join(missing, ", ") + "."}
		return gapReply(g, nearCourses(cat, skills)), g
	case semantic.KindEvent:
		if n := upcomingEvents(cat, now, skills); n > 0 {
			return "", nil
		}
		topic := ""
		if len(names) > 0 {
			topic = " по " + strings.Join(names, ", ")
		}
		g := &CatalogGap{Kind: want, Skills: skills, Text: "Сейчас в каталоге нет запланированных мероприятий" + topic + "."}
		return gapReply(g, nil), g
	case semantic.KindVacancy:
		var near []string
		for _, v := range activeVacancies(cat, skills, ranked) {
			near = append(near, fmt.Sprintf("«%s» — %s", v.Title, v.Company))
			if len(near) == 3 {
				break
			}
		}
		if len(near) > 0 && len(skills) == 0 {
			// общий вопрос «какие есть стажировки» — показываем подходящие по профилю
			return "Из стажировок платформы тебе по профилю ближе всего:\n• " + strings.Join(near, "\n• ") +
				"\n\nХочешь, разберём требования одной из них и чего не хватает?", nil
		}
		if len(near) > 0 {
			return "", nil
		}
		g := &CatalogGap{Kind: want, Skills: skills, Text: "В каталоге платформы сейчас нет открытых стажировок под " + orAll(names) + "."}
		return gapReply(g, nil), g
	}
	return "", nil
}

func orAll(names []string) string {
	if len(names) == 0 {
		return "этот запрос"
	}
	return strings.Join(names, ", ")
}

func gapReply(g *CatalogGap, near []string) string {
	var b strings.Builder
	b.WriteString(g.Text + " Я советую только то, что есть на платформе, поэтому не буду подставлять " + kindRu[g.Kind][1] + " со стороны.")
	if len(near) > 0 {
		b.WriteString("\n\nБлизкое по теме из каталога:\n• " + strings.Join(near, "\n• "))
	}
	b.WriteString("\n\nЧто можно сделать: ")
	switch g.Kind {
	case semantic.KindCourse:
		b.WriteString("взять небольшой самостоятельный проект по этой теме, спросить карьерного консультанта платформы или вернуться позже — каталог пополняется, и траектория перестроится сама. В траектории этот пробел будет отмечен.")
	case semantic.KindEvent:
		b.WriteString("загляни в раздел мероприятий позже, а пока могу подобрать материалы по теме или помочь подготовить вопросы эксперту.")
	default:
		b.WriteString("подтянуть навыки, которых обычно просят в таких стажировках, и следить за новыми — платформа пришлёт уведомление. Могу показать стажировки по соседним направлениям.")
	}
	return b.String()
}

func gapBlock(g *CatalogGap) string {
	if g == nil {
		return ""
	}
	return "НЕТ В КАТАЛОГЕ: " + g.Text + " Скажи об этом прямо, не придумывай и не советуй сторонние курсы, стажировки или мероприятия; предложи самостоятельный шаг или близкое из каталога.\n"
}

func hasCourse(cat *matching.Catalog, skill string) bool {
	for i := range cat.Courses {
		if !cat.Courses[i].IsActive {
			continue
		}
		for _, cs := range cat.Courses[i].Skills {
			if cs.Skill == skill {
				return true
			}
		}
	}
	return false
}

// nearCourses — материалы по соседним навыкам той же компетенции не ищем: только по тем же словам в названии.
func nearCourses(cat *matching.Catalog, skills []string) []string {
	var out []string
	for i := range cat.Courses {
		c := &cat.Courses[i]
		if !c.IsActive {
			continue
		}
		title := strings.ToLower(c.Title)
		for _, s := range skills {
			if n := strings.ToLower(cat.SkillName(s)); len([]rune(n)) >= 3 && strings.Contains(title, n) {
				out = append(out, "«"+c.Title+"»")
				break
			}
		}
		if len(out) == 3 {
			break
		}
	}
	return out
}

func upcomingEvents(cat *matching.Catalog, now time.Time, skills []string) int {
	n := 0
	for i := range cat.Events {
		e := &cat.Events[i]
		if e.StartsAt.Before(now) {
			continue
		}
		if len(skills) == 0 || overlaps(e.Skills, skills) {
			n++
		}
	}
	return n
}

func activeVacancies(cat *matching.Catalog, skills []string, ranked []matching.RoleMatch) []*domain.Vacancy {
	var out []*domain.Vacancy
	seen := map[string]bool{}
	add := func(v *domain.Vacancy) {
		if v.IsActive && !seen[v.ID] {
			seen[v.ID] = true
			out = append(out, v)
		}
	}
	if len(skills) > 0 {
		for i := range cat.Vacancies {
			v := &cat.Vacancies[i]
			for _, rs := range v.Skills {
				if contains(skills, rs.Skill) {
					add(v)
					break
				}
			}
		}
		return out
	}
	for _, m := range ranked {
		for i := range cat.Vacancies {
			if cat.Vacancies[i].RoleID == m.RoleID {
				add(&cat.Vacancies[i])
			}
		}
	}
	return out
}

func overlaps(a, b []string) bool {
	for _, x := range a {
		if contains(b, x) {
			return true
		}
	}
	return false
}
