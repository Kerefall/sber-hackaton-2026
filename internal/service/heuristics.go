package service

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
)

// Словари для правил: используются mock-провайдером, как фолбэк при сбое LLM
// и как «канонические» теги, к которым LLM приводит извлечённые факты.

var interestKeywords = map[string][]string{
	"программирование": {"программ", "код", "кодить", "разработ", "python", "java", "сайт", "приложени", "бэкенд", "фронтенд"},
	"анализ данных":    {"данны", "аналит", "статист", "таблиц", "excel", "цифр", "числа", "закономерн"},
	"математика":       {"математ", "алгебр", "формул", "задачи решать"},
	"дизайн":           {"дизайн", "рисова", "рисую", "figma", "интерфейс", "визуал", "иллюстр", "красиво"},
	"творчество":       {"творч", "креатив", "придумыва", "идеи"},
	"тексты":           {"текст", "писать статьи", "пишу статьи", "статьи", "копирайт", "редакт", "блог", "сочиня"},
	"общение с людьми": {"общат", "общени", "люди", "людьми", "коммуник", "знакомит", "переговор"},
	"помощь людям":     {"помога", "поддерж", "польз", "волонт"},
	"бизнес":           {"бизнес", "предприним", "стартап", "продаж", "деньги зарабат"},
	"маркетинг":        {"маркет", "реклам", "smm", "продвиж", "бренд", "соцсет"},
	"управление":       {"управл", "руковод", "лидер", "организовыва", "координ", "менедж"},
	"исследования":     {"исследова", "наук", "эксперимент", "изуча"},
	"технологии":       {"технолог", "гаджет", "ии", "нейросет", "искусствен", "железо", "it"},
	"игры":             {"игр", "гейм", "геймдев"},
	"финансы":          {"финанс", "инвест", "бухгал", "экономик", "экономич", "банк"},
	"право":            {"юрист", "юрид", "юриспруд", "законодат", "правовед", "право "},
	"обучение":         {"учить других", "преподава", "наставни", "объяснять", "обучени"},
	"психология":       {"психолог", "мотивац", "поведени"},
	"инженерия":        {"инженер", "механ", "электрон", "робот", "схем", "конструир"},
	"безопасность":     {"безопасн", "хакер", "защит", "кибер"},
	"продукт":          {"продукт", "пользовател", "ux", "проблемы людей"},
	"медиа":            {"видео", "монтаж", "медиа", "подкаст", "фото"},
}

var valueKeywords = map[string][]string{
	"удалённая работа":      {"удален", "удалён", "из дома", "remote", "дистанц"},
	"высокий доход":         {"деньг", "зарплат", "доход", "зарабат", "богат"},
	"творчество":            {"творч", "креатив", "самовыраж"},
	"польза людям":          {"польз", "помога", "смысл", "менять мир", "социальн"},
	"стабильность":          {"стабильн", "надежн", "надёжн", "гарант"},
	"карьерный рост":        {"рост", "карьер", "развива", "повышени"},
	"гибкий график":         {"гибк", "свободный график", "сам планир"},
	"работа в команде":      {"команд", "коллектив"},
	"самостоятельность":     {"самостоятел", "сам себе", "независим", "один работать"},
	"влияние на продукт":    {"влиян", "результат видеть", "видеть результат"},
	"обучение и развитие":   {"учиться", "новое узнава", "развитие"},
	"международные проекты": {"международ", "за границ", "английск", "иностран"},
}

var negativeMarkers = []string{"не нрав", "не хочу", "не интерес", "скучн", "ненавиж", "не моё", "не мое", "не люблю", "не для меня", "терпеть не могу"}

// Маркеры кризисного состояния. Сознательно консервативны: лучше лишний раз предложить поддержку.
var crisisMarkers = []string{"не хочу жить", "покончить с собой", "суицид", "убить себя", "самоповрежд", "нет смысла жить",
	"лучше бы меня не было", "свести счеты", "свести счёты", "порезать себя", "хочу умереть"}
var distressMarkers = []string{"депресс", "паник", "не справляюсь", "выгоран", "постоянно плачу", "очень тяжело", "всё бессмысленно", "все бессмысленно"}

var (
	reCourseYear = regexp.MustCompile(`(\d)\s*(?:-?(?:й|ом|м))?\s*курс`)
	reHours      = regexp.MustCompile(`(\d{1,2})\s*(?:час|ч\.?)\S*\s*(?:в|за)\s*неделю`)
)

// Extraction — факты, извлечённые из реплики студента.
type Extraction struct {
	Interests     []string            `json:"interests"`
	Values        []string            `json:"values"`
	Constraints   []string            `json:"constraints"`
	Skills        []domain.SkillLevel `json:"skills"`
	Experience    []string            `json:"experience"`
	Goals         string              `json:"goals"`
	LikedRoles    []string            `json:"liked_roles"`
	DislikedRoles []string            `json:"disliked_roles"`
	// DislikedInterests — интересы, о которых сказано отрицательно («программировать не нравится»).
	DislikedInterests []string `json:"disliked_interests"`
	CourseYear        int      `json:"course_year"`
	Specialty         string   `json:"specialty"`
	WeeklyHours       int      `json:"weekly_hours"`
	PreferFormat      string   `json:"prefer_format"`
	Mood              string   `json:"mood"`
	Safety            string   `json:"safety"` // none | distress | crisis
	ReadyForPlans     bool     `json:"ready_for_plans"`
	NextFocus         string   `json:"next_focus"`
	SessionSummary    string   `json:"session_summary"`
}

func containsAny(text string, keys []string) bool {
	for _, k := range keys {
		if strings.Contains(text, k) {
			return true
		}
	}
	return false
}

// DetectSafety — быстрая проверка до вызова LLM.
func DetectSafety(text string) string {
	t := strings.ToLower(strings.ReplaceAll(text, "ё", "е"))
	if containsAny(t, crisisMarkers) {
		return "crisis"
	}
	if containsAny(t, distressMarkers) {
		return "distress"
	}
	return "none"
}

// reClause делит реплику на смысловые части, чтобы отрицание в одной части
// («а вот продажи мне не нравятся») не переносилось на другую («аналитик звучит интересно»).
var reClause = regexp.MustCompile(`[.!?;\n]+|,?\s+(?:а|но|однако|зато)\s+`)

func isNegative(clause string) bool {
	return containsAny(" "+clause, negativeMarkersSpaced)
}

var negativeMarkersSpaced = func() []string {
	out := make([]string, len(negativeMarkers))
	for i, m := range negativeMarkers {
		out[i] = " " + m // «мне нравится» не должно совпадать с «не нрав»
	}
	return out
}()

// HeuristicExtract — извлечение фактов правилами.
func HeuristicExtract(cat *matching.Catalog, text string) Extraction {
	t := strings.ToLower(strings.ReplaceAll(text, "ё", "е"))
	ex := Extraction{Safety: DetectSafety(text), Mood: "neutral"}
	seen := map[string]bool{}
	add := func(dst *[]string, v string) {
		if !seen[v] {
			seen[v] = true
			*dst = append(*dst, v)
		}
	}
	for _, clause := range reClause.Split(t, -1) {
		clause = strings.TrimSpace(clause)
		if clause == "" {
			continue
		}
		negative := isNegative(clause)
		if negative {
			// роли, о которых сказано негативно
			for _, r := range cat.Roles {
				if roleMentioned(clause, r.Title) {
					add(&ex.DislikedRoles, r.ID)
				}
			}
			for tag, keys := range interestKeywords {
				if containsAny(clause, keys) {
					add(&ex.DislikedInterests, tag)
				}
			}
			continue
		}
		for tag, keys := range interestKeywords {
			if containsAny(clause, keys) {
				add(&ex.Interests, tag)
			}
		}
		for tag, keys := range valueKeywords {
			if containsAny(clause, keys) {
				add(&ex.Values, "v:"+tag)
			}
		}
		for _, id := range cat.FindSkillsInText(clause) {
			if seen["s:"+id] {
				continue
			}
			seen["s:"+id] = true
			lvl := 2.0
			if containsAny(clause, []string{"хорошо", "уверенно", "отлично", "свободно"}) {
				lvl = 3
			}
			if containsAny(clause, []string{"немного", "начал", "основы", "чуть-чуть", "базово"}) {
				lvl = 1
			}
			ex.Skills = append(ex.Skills, domain.SkillLevel{Skill: id, Level: lvl, Source: "dialog"})
		}
		for _, r := range cat.Roles {
			if roleMentioned(clause, r.Title) {
				add(&ex.LikedRoles, r.ID)
			}
		}
	}
	for i, v := range ex.Values {
		ex.Values[i] = strings.TrimPrefix(v, "v:")
	}
	ex.Specialty = extractSpecialty(t)
	if m := reCourseYear.FindStringSubmatch(t); m != nil {
		ex.CourseYear, _ = strconv.Atoi(m[1])
	}
	if m := reHours.FindStringSubmatch(t); m != nil {
		ex.WeeklyHours, _ = strconv.Atoi(m[1])
	}
	switch {
	case strings.Contains(t, "онлайн") || strings.Contains(t, "дистанц"):
		ex.PreferFormat = "online"
	case strings.Contains(t, "очно") || strings.Contains(t, "офлайн") || strings.Contains(t, "вживую"):
		ex.PreferFormat = "offline"
	}
	if strings.Contains(t, "нет времени") || strings.Contains(t, "мало времени") || strings.Contains(t, "работаю") {
		ex.Constraints = append(ex.Constraints, "мало свободного времени")
	}
	switch {
	case ex.Safety != "none":
		ex.Mood = "distressed"
	case containsAny(t, []string{"не знаю", "запутал", "растерян", "сомнева", "боюсь", "страшно", "тревож"}):
		ex.Mood = "uncertain"
	case containsAny(t, []string{"интересно", "здорово", "класс", "нравится", "круто", "хочу"}):
		ex.Mood = "engaged"
	}
	ex.ReadyForPlans = containsAny(t, []string{"траектор", "план развития", "что мне делать", "с чего начать", "покажи вариант", "предложи вариант", "какие шаги"})
	return ex
}

// roleMentioned: роль считается упомянутой, если в тексте встречаются ВСЕ значимые слова
// хотя бы одного варианта её названия (с учётом словоформ). Варианты разделяются «/» и «(…)»:
// «HR-специалист / рекрутер» упоминается и как «рекрутер»; «аналитик» сам по себе не выбирает
// одну из нескольких ролей-аналитиков, а «аналитиком данных» — выбирает.
func roleMentioned(text, title string) bool {
	text = " " + matching.NormalizeText(text)
	alts := strings.FieldsFunc(strings.ToLower(title), func(r rune) bool { return r == '/' || r == '(' || r == ')' })
	for _, alt := range alts {
		words := strings.Fields(matching.NormalizeText(alt))
		var sig []string
		for _, w := range words {
			if len([]rune(w)) >= 3 && w != "junior" {
				sig = append(sig, w)
			}
		}
		if len(sig) == 0 {
			continue
		}
		all := true
		for _, w := range sig {
			if !strings.Contains(text, " "+stem(w)) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

func stem(w string) string {
	r := []rune(w)
	if len(r) >= 6 {
		return string(r[:len(r)-2])
	}
	return w
}

// ---------- Полнота профиля ----------

type field struct {
	key, label string
	weight     float64
	filled     func(p *domain.StudentProfile, hasTest bool) bool
}

var profileFields = []field{
	{"specialty", "направление обучения", 1, func(p *domain.StudentProfile, _ bool) bool { return p.Specialty != "" }},
	{"course_year", "курс", 0.5, func(p *domain.StudentProfile, _ bool) bool { return p.CourseYear > 0 }},
	{"interests", "интересы (что увлекает)", 2, func(p *domain.StudentProfile, _ bool) bool { return len(p.Interests) >= 2 }},
	{"values", "что важно в работе", 1.5, func(p *domain.StudentProfile, _ bool) bool { return len(p.Values) >= 1 }},
	{"skills", "навыки и опыт", 1.5, func(p *domain.StudentProfile, _ bool) bool { return len(p.Skills) >= 3 }},
	{"goals", "цели на ближайший год", 1, func(p *domain.StudentProfile, _ bool) bool { return p.Goals != "" }},
	{"weekly_hours", "сколько времени готов уделять развитию", 0.5, func(p *domain.StudentProfile, _ bool) bool { return p.WeeklyHours > 0 }},
	{"prefer_format", "предпочтительный формат обучения", 0.5, func(p *domain.StudentProfile, _ bool) bool { return p.PreferFormat != "" && p.PreferFormat != "any" }},
	{"soft_skills_test", "результаты теста на мягкие навыки", 1, func(_ *domain.StudentProfile, t bool) bool { return t }},
}

// ComputeCompleteness заполняет Completeness и Missing.
func ComputeCompleteness(p *domain.StudentProfile, hasTest bool) {
	var total, got float64
	p.Missing = p.Missing[:0]
	for _, f := range profileFields {
		total += f.weight
		if f.filled(p, hasTest) {
			got += f.weight
		} else {
			p.Missing = append(p.Missing, f.label)
		}
	}
	p.Completeness = float64(int(got/total*100)) / 100
}

// MergeExtraction аккуратно вливает извлечённые факты в профиль (не перетирая заполненное).
func MergeExtraction(p *domain.StudentProfile, ex Extraction) (changed []string) {
	addAll := func(dst *[]string, src []string, label string) {
		for _, s := range src {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			dup := false
			for _, d := range *dst {
				if strings.EqualFold(d, s) {
					dup = true
					break
				}
			}
			if !dup {
				*dst = append(*dst, s)
				changed = append(changed, label+": "+s)
			}
		}
	}
	for _, it := range ex.DislikedInterests {
		if contains(p.Interests, it) && !contains(ex.Interests, it) {
			p.Interests = remove(p.Interests, it)
			changed = append(changed, "интерес снят: "+it)
		}
	}
	addAll(&p.Interests, ex.Interests, "интерес")
	addAll(&p.Values, ex.Values, "ценность")
	addAll(&p.Constraints, ex.Constraints, "ограничение")
	addAll(&p.Experience, ex.Experience, "опыт")
	for _, s := range ex.Skills {
		found := false
		for i := range p.Skills {
			if p.Skills[i].Skill == s.Skill {
				found = true
				// подтверждённый задачами или тестом уровень словами из диалога не меняется
				protected := p.Skills[i].Source == "assessment" || p.Skills[i].Source == VerifiedSource
				// последнее сказанное важнее: «знаю немного» после «знаю хорошо» понижает уровень из диалога
				lower := s.Level <= p.Skills[i].Level-2 && p.Skills[i].Source == "dialog"
				if !protected && (s.Level > p.Skills[i].Level || lower) {
					p.Skills[i].Level = s.Level
				}
			}
		}
		if !found && s.Skill != "" {
			if s.Source == "" {
				s.Source = "dialog"
			}
			p.Skills = append(p.Skills, s)
			changed = append(changed, "навык: "+s.Skill)
		}
	}
	for _, id := range ex.LikedRoles {
		p.DislikedRole = remove(p.DislikedRole, id)
		if !contains(p.LikedRoles, id) {
			p.LikedRoles = append(p.LikedRoles, id)
			changed = append(changed, "откликнулась роль")
		}
	}
	for _, id := range ex.DislikedRoles {
		p.LikedRoles = remove(p.LikedRoles, id)
		if !contains(p.DislikedRole, id) {
			p.DislikedRole = append(p.DislikedRole, id)
			changed = append(changed, "не откликнулась роль")
		}
	}
	if ex.Goals != "" && p.Goals == "" {
		p.Goals = ex.Goals
		changed = append(changed, "цель")
	}
	if ex.CourseYear > 0 && ex.CourseYear <= 6 && ex.CourseYear != p.CourseYear {
		p.CourseYear = ex.CourseYear
		changed = append(changed, "курс")
	}
	if ex.Specialty != "" && p.Specialty == "" {
		p.Specialty = ex.Specialty
		changed = append(changed, "направление")
	}
	if ex.WeeklyHours > 0 && ex.WeeklyHours <= 60 && ex.WeeklyHours != p.WeeklyHours {
		p.WeeklyHours = ex.WeeklyHours
		changed = append(changed, "время на развитие: "+strconv.Itoa(ex.WeeklyHours)+" ч/нед")
	}
	if (ex.PreferFormat == "online" || ex.PreferFormat == "offline") && ex.PreferFormat != p.PreferFormat {
		p.PreferFormat = ex.PreferFormat
		changed = append(changed, "формат обучения: "+ex.PreferFormat)
	}
	return changed
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func remove(xs []string, x string) []string {
	out := xs[:0]
	for _, v := range xs {
		if v != x {
			out = append(out, v)
		}
	}
	return out
}
