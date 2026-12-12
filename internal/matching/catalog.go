// Package matching — детерминированный движок подбора ролей и шагов развития
// по единому каталогу платформы. Работает без LLM и служит «заземлением» для неё.
package matching

import (
	"strings"
	"time"
	"unicode"

	"github.com/pulse/career-assistant/internal/domain"
)

// Catalog — снимок каталога платформы в памяти.
type Catalog struct {
	Skills    map[string]domain.Skill
	Roles     []domain.JobRole
	Courses   []domain.Course
	Events    []domain.Event
	Vacancies []domain.Vacancy

	roleByID    map[string]*domain.JobRole
	courseByID  map[string]*domain.Course
	eventByID   map[string]*domain.Event
	vacancyByID map[string]*domain.Vacancy
	aliasIndex  map[string]string // нормализованное имя/синоним -> id навыка
	LoadedAt    time.Time
	ratings     map[string]Rating // общие оценки студентов
	RatingsAt   time.Time
}

func NewCatalog(skills []domain.Skill, roles []domain.JobRole, courses []domain.Course, events []domain.Event, vacancies []domain.Vacancy) *Catalog {
	c := &Catalog{
		Skills:      map[string]domain.Skill{},
		roleByID:    map[string]*domain.JobRole{},
		courseByID:  map[string]*domain.Course{},
		eventByID:   map[string]*domain.Event{},
		vacancyByID: map[string]*domain.Vacancy{},
		aliasIndex:  map[string]string{},
		LoadedAt:    time.Now(),
	}
	for _, s := range skills {
		c.Skills[s.ID] = s
		c.aliasIndex[NormalizeText(s.ID)] = s.ID
		c.aliasIndex[NormalizeText(s.Name)] = s.ID
		for _, a := range s.Aliases {
			c.aliasIndex[NormalizeText(a)] = s.ID
		}
	}
	c.Roles = roles
	for i := range c.Roles {
		c.roleByID[c.Roles[i].ID] = &c.Roles[i]
	}
	for _, co := range courses {
		if co.IsActive {
			c.Courses = append(c.Courses, co)
		}
	}
	for i := range c.Courses {
		c.courseByID[c.Courses[i].ID] = &c.Courses[i]
	}
	now := time.Now()
	for _, e := range events {
		if e.StartsAt.After(now) {
			c.Events = append(c.Events, e)
		}
	}
	for i := range c.Events {
		c.eventByID[c.Events[i].ID] = &c.Events[i]
	}
	for _, v := range vacancies {
		if v.IsActive {
			c.Vacancies = append(c.Vacancies, v)
		}
	}
	for i := range c.Vacancies {
		c.vacancyByID[c.Vacancies[i].ID] = &c.Vacancies[i]
	}
	return c
}

func (c *Catalog) Role(id string) *domain.JobRole    { return c.roleByID[id] }
func (c *Catalog) Course(id string) *domain.Course   { return c.courseByID[id] }
func (c *Catalog) Event(id string) *domain.Event     { return c.eventByID[id] }
func (c *Catalog) Vacancy(id string) *domain.Vacancy { return c.vacancyByID[id] }
func (c *Catalog) SkillName(id string) string {
	if s, ok := c.Skills[id]; ok {
		return s.Name
	}
	return id
}

func (c *Catalog) IsSoft(id string) bool {
	return c.Skills[id].Category == domain.SkillSoft
}

// NormalizeSkill приводит произвольное название навыка из внешней системы к id справочника.
func (c *Catalog) NormalizeSkill(name string) (string, bool) {
	key := NormalizeText(name)
	if id, ok := c.aliasIndex[key]; ok {
		return id, true
	}
	return "", false
}

// FindSkillsInText ищет упоминания навыков (по названиям и синонимам) в свободном тексте.
func (c *Catalog) FindSkillsInText(text string) []string {
	norm := " " + NormalizeText(text) + " "
	words := strings.Fields(norm)
	seen := map[string]bool{}
	var out []string
	for alias, id := range c.aliasIndex {
		if len([]rune(alias)) < 2 || seen[id] {
			continue
		}
		if strings.Contains(norm, " "+alias+" ") || (len([]rune(alias)) >= 5 && strings.Contains(norm, " "+alias)) ||
			(aliasStem(alias) != "" && strings.Contains(norm, " "+aliasStem(alias))) || phraseMatch(words, alias) {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// phraseMatch — многословный синоним в другой словоформе: «информационная безопасность» находит
// «по информационной безопасности», «компьютерные сети» — «компьютерных сетей». Каждое слово сравнивается
// по основе (без окончания из гласных), короткие слова и предлоги — целиком.
func phraseMatch(words []string, alias string) bool {
	parts := strings.Fields(alias)
	if len(parts) < 2 {
		return false
	}
	stems := make([]string, len(parts))
	for i, p := range parts {
		stems[i] = phraseStem(p)
	}
	for start := 0; start+len(stems) <= len(words); start++ {
		ok := true
		for i, st := range stems {
			w := words[start+i]
			if len([]rune(st)) < 3 {
				ok = w == parts[i]
			} else {
				ok = strings.HasPrefix(w, st) && len([]rune(w))-len([]rune(st)) <= 3
			}
			if !ok {
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// phraseStem отрезает до двух конечных гласных (и й, ь), оставляя не меньше 3 букв.
func phraseStem(w string) string {
	r := []rune(w)
	cut := 0
	for cut < 2 && len(r)-cut > 3 && strings.ContainsRune("аеиоуыэюяйь", r[len(r)-1-cut]) {
		cut++
	}
	return string(r[:len(r)-cut])
}

// aliasStem — основа однословного русского синонима для поиска в другой словоформе:
// «статистика» находит «статистики», «английский» — «английского». Только если основа не короче 7 букв:
// короткие основы дают ложные совпадения («тексты» → «текст», «финансы» → «финансовый аналитик»).
func aliasStem(alias string) string {
	if strings.Contains(alias, " ") {
		return ""
	}
	r := []rune(alias)
	if len(r) < 6 || r[0] < 'а' || r[0] > 'я' {
		return ""
	}
	cut := 0
	for cut < 2 && strings.ContainsRune("аеиоуыэюяйь", r[len(r)-1-cut]) {
		cut++
	}
	if cut == 0 || len(r)-cut < 7 {
		return ""
	}
	return string(r[:len(r)-cut])
}

// NormalizeText — нижний регистр, без пунктуации, ё→е, схлопнутые пробелы.
func NormalizeText(s string) string {
	s = strings.ToLower(strings.ReplaceAll(s, "ё", "е"))
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '+' || r == '#' {
			b.WriteRune(r)
			space = false
		} else if !space {
			b.WriteRune(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

// fuzzyContains — совпадение тегов с учётом словоформ (общий префикс ≥ 5 символов или вхождение).
func fuzzyContains(a, b string) bool {
	a, b = NormalizeText(a), NormalizeText(b)
	if a == "" || b == "" {
		return false
	}
	if a == b || strings.Contains(a, b) || strings.Contains(b, a) {
		return true
	}
	ra, rb := []rune(a), []rune(b)
	n := 0
	for n < len(ra) && n < len(rb) && ra[n] == rb[n] {
		n++
	}
	return n >= 5
}

func overlap(tags, wants []string) (matched []string) {
	for _, t := range tags {
		for _, w := range wants {
			if fuzzyContains(t, w) {
				matched = append(matched, t)
				break
			}
		}
	}
	return matched
}

// HasMaterial — есть ли в каталоге хоть один активный курс/материал или будущее мероприятие,
// развивающие навык. Нет — значит, разрыв по навыку план закрыть не может, и это надо сказать прямо.
func (c *Catalog) HasMaterial(skill string) bool {
	for i := range c.Courses {
		if !c.Courses[i].IsActive {
			continue
		}
		for _, cs := range c.Courses[i].Skills {
			if cs.Skill == skill {
				return true
			}
		}
	}
	now := time.Now()
	for i := range c.Events {
		if c.Events[i].StartsAt.Before(now) {
			continue
		}
		for _, s := range c.Events[i].Skills {
			if s == skill {
				return true
			}
		}
	}
	return false
}
