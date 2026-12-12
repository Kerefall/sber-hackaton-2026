package service

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/pulse/career-assistant/internal/matching"
)

// Разбор текста вакансии правилами: разделы, навыки со словоформами, уровень, опыт, формат, зарплата.
// Работает без LLM; если LLM доступна, её разбор объединяется с этим (см. vacancy.go).

// Раздел вакансии, в котором упомянут навык.
const (
	sectionRequired = "required" // требования
	sectionDuties   = "duties"   // обязанности: навык нужен, но формально не требование
	sectionNice     = "nice"     // будет плюсом
	sectionOffer    = "offer"    // условия: навыки отсюда не считаются требованиями
	sectionNone     = ""
)

// ParsedRequirement — навык из текста вакансии.
type ParsedRequirement struct {
	Skill    string
	Level    float64
	Section  string
	Evidence string // строка вакансии, где он найден
}

// ParsedVacancy — что удалось понять из текста.
type ParsedVacancy struct {
	Title        string
	Company      string
	Level        string // internship | junior | middle | senior | lead | ""
	Experience   int    // требуемый опыт, лет (0 — не указан)
	Format       string // remote | hybrid | office | ""
	SalaryFrom   int
	SalaryTo     int
	Requirements []ParsedRequirement
	Unknown      []string // инструменты и технологии, которых нет в справочнике навыков
	Other        []string // требования не про навыки: образование, гражданство, график…
}

var (
	reExperience = regexp.MustCompile(`(?i)опыт[а-я ]{0,30}?(?:от|не менее|более|больше)?\s*(\d{1,2})(?:[-–]\d{1,2})?\+?\s*(?:год|лет)`)
	reExpEn      = regexp.MustCompile(`(?i)(\d{1,2})\+?\s*years?`)
	reSalary     = regexp.MustCompile(`(?i)(?:(от|до)\s*)?(\d{2,3}(?:[\s\x{00a0}]?\d{3})?)\s*(?:000\s*)?(?:₽|руб|р\.|rub|тыс)`)
	reRange      = regexp.MustCompile(`(?i)(?:^|\D)(\d{2,3})[\s\x{00a0}]?(\d{3})\s*(?:[-–—]|до)\s*(\d{2,3})[\s\x{00a0}]?(\d{3})(?:\D|$)`)
	reLatinTerm  = regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9+#.\-]{1,24}\b`)
	reBullet     = regexp.MustCompile(`^[\s•·\-–—*●▪◦>]+`)
)

var sectionHeaders = []struct {
	section string
	keys    []string
}{
	{sectionNice, []string{"будет плюсом", "будет преимуществом", "плюсом будет", "преимуществом будет", "желательно", "nice to have", "приветствуется"}},
	{sectionRequired, []string{"требования", "мы ждем", "мы ожидаем", "ожидаем от", "что нужно", "нам важно", "ты нам подходишь", "мы ищем", "requirements", "must have", "что мы ждем", "кого мы ищем", "наши ожидания"}},
	{sectionDuties, []string{"обязанности", "задачи", "чем предстоит", "что делать", "чем ты будешь", "чем вы будете", "responsibilities", "что предстоит"}},
	{sectionOffer, []string{"условия", "мы предлагаем", "что мы предлагаем", "что мы даем", "бонусы", "мы даем", "offer", "плюшки", "о компании", "о нас"}},
}

// stopTerms — латинские слова, которые не являются инструментами.
var stopTerms = map[string]bool{
	"it": true, "hr": true, "ооо": true, "llc": true, "and": true, "the": true, "or": true, "of": true, "for": true, "with": true,
	"in": true, "to": true, "a": true, "an": true, "we": true, "you": true, "our": true, "is": true, "are": true, "be": true,
	"senior": true, "middle": true, "junior": true, "lead": true, "intern": true, "internship": true, "trainee": true,
	"remote": true, "office": true, "hybrid": true, "team": true, "teamlead": true, "e-mail": true, "email": true, "www": true,
	"http": true, "https": true, "com": true, "ru": true, "pdf": true, "cv": true, "dms": true, "vs": true, "etc": true, "b2b": true,
	"b2c": true, "it-": true, "ms": true, "office.": true, "ok": true, "years": true, "year": true, "experience": true, "knowledge": true,
	"skills": true, "requirements": true, "responsibilities": true, "nice": true, "have": true, "must": true, "will": true, "plus": true,
	// уровни владения языком
	"a1": true, "a2": true, "b1": true, "b2": true, "c1": true, "c2": true, "native": true, "upper-intermediate": true, "intermediate": true,
	// слова из названий должностей
	"data": true, "analyst": true, "developer": true, "engineer": true, "manager": true, "designer": true, "specialist": true,
	"product": true, "project": true, "business": true, "marketing": true, "sales": true, "support": true, "assistant": true,
	"head": true, "chief": true, "officer": true, "consultant": true, "researcher": true, "scientist": true, "architect": true,
	"qa": true, "ux": true, "ui": true, "smm": true, "seo": true, "pr": true, "ceo": true, "cto": true, "frontend": true, "backend": true,
	"fullstack": true, "devops": true, "tester": true, "trainee.": true, "game": true, "middle+": true, "senior+": true,
}

func detectSection(line string) (string, bool) {
	l := strings.ToLower(strings.ReplaceAll(line, "ё", "е"))
	l = strings.TrimSpace(reBullet.ReplaceAllString(l, ""))
	for _, h := range sectionHeaders {
		for _, k := range h.keys {
			if strings.HasPrefix(l, k) {
				// заголовок — короткая строка; длинная строка со словом «требования» — это пункт
				if utf8.RuneCountInString(l) <= len([]rune(k))+40 || strings.HasSuffix(strings.TrimSpace(l), ":") {
					return h.section, true
				}
			}
		}
	}
	return "", false
}

func vacancyLevel(text string) string {
	t := strings.ToLower(text)
	switch {
	case containsAny(t, []string{"стажер", "стажёр", "стажировк", "intern", "trainee", "практикант"}):
		return "internship"
	case containsAny(t, []string{"junior", "джун", "младший", "начинающ", "без опыта"}):
		return "junior"
	case containsAny(t, []string{"team lead", "тимлид", "руководител", "head of", "lead "}):
		return "lead"
	case containsAny(t, []string{"senior", "сеньор", "ведущий", "старший"}):
		return "senior"
	case containsAny(t, []string{"middle", "мидл"}):
		return "middle"
	}
	return ""
}

func levelForVacancy(level string, exp int) float64 {
	switch {
	case level == "senior" || level == "lead" || exp >= 3:
		return 4
	case level == "middle" || exp >= 1:
		return 3
	}
	return 2
}

// lineLevel уточняет уровень навыка по формулировке строки.
func lineLevel(line string, base float64) float64 {
	l := strings.ToLower(line)
	switch {
	case containsAny(l, []string{"глубок", "эксперт", "отличн", "продвинут", "свободн"}):
		return clamp(base+1, 1, 5)
	case containsAny(l, []string{"уверенн", "хорош", "опыт работы с", "опыт разработки", "коммерческ"}):
		return clamp(base+0.5, 1, 5)
	case containsAny(l, []string{"базов", "основ", "понимани", "представлени", "знакомство", "начальн", "готовность изучать", "желание изучать", "желание разбираться"}):
		return clamp(base-1, 1, 5)
	}
	return base
}

// ParseVacancy разбирает текст вакансии правилами.
func ParseVacancy(cat *matching.Catalog, text string) ParsedVacancy {
	var v ParsedVacancy
	lines := strings.Split(strings.ReplaceAll(text, "\r", ""), "\n")
	for _, l := range lines {
		l = strings.TrimSpace(reBullet.ReplaceAllString(l, ""))
		// «Разбери вакансию, подхожу ли я?» перед текстом — просьба студента, а не название
		if l != "" && (strings.HasSuffix(l, "?") || containsAny(strings.ToLower(l), vacancyAskPhrases)) {
			continue
		}
		if l != "" {
			if _, isHeader := detectSection(l); !isHeader && utf8.RuneCountInString(l) <= 90 {
				v.Title = strings.TrimRight(l, ".:")
			}
			break
		}
	}
	v.Level = vacancyLevel(v.Title)
	if v.Level == "" {
		v.Level = vacancyLevel(text)
	}
	if m := reExperience.FindStringSubmatch(text); m != nil {
		v.Experience, _ = strconv.Atoi(m[1])
	} else if m := reExpEn.FindStringSubmatch(text); m != nil {
		v.Experience, _ = strconv.Atoi(m[1])
	}
	if v.Experience > 15 {
		v.Experience = 0
	}
	if containsAny(strings.ToLower(text), []string{"без опыта", "опыт не обязателен", "опыт не требуется", "можно без опыта"}) {
		v.Experience = 0
	}
	low := strings.ToLower(text)
	switch {
	case containsAny(low, []string{"удален", "удалён", "remote", "из дома", "дистанц"}):
		v.Format = "remote"
		if containsAny(low, []string{"гибрид", "hybrid"}) {
			v.Format = "hybrid"
		}
	case containsAny(low, []string{"гибрид", "hybrid"}):
		v.Format = "hybrid"
	case containsAny(low, []string{"в офисе", "офис", "office"}):
		v.Format = "office"
	}
	v.SalaryFrom, v.SalaryTo = parseSalary(text)

	base := levelForVacancy(v.Level, v.Experience)
	section := sectionNone
	found := map[string]int{} // skill → индекс в Requirements
	known := map[string]bool{}
	for _, raw := range lines {
		line := strings.TrimSpace(reBullet.ReplaceAllString(raw, ""))
		if line == "" {
			continue
		}
		if sec, ok := detectSection(line); ok {
			section = sec
			// «Будет плюсом: Docker» — заголовок и пункт в одной строке
			if i := strings.Index(line, ":"); i < 0 || strings.TrimSpace(line[i+1:]) == "" {
				continue
			}
		}
		if section == sectionOffer {
			continue
		}
		lineSection := section
		if containsAny(strings.ToLower(line), []string{"будет плюсом", "будет преимуществом", "желательно", "приветствуется", "плюсом будет"}) {
			lineSection = sectionNice
		}
		if lineSection == sectionNone {
			lineSection = sectionRequired
		}
		skills := cat.FindSkillsInText(stripHeaderWords(line))
		sort.Strings(skills)
		for _, id := range skills {
			known[strings.ToLower(id)] = true
			req := ParsedRequirement{Skill: id, Level: lineLevel(line, base), Section: lineSection, Evidence: truncate(line, 160)}
			if i, ok := found[id]; ok {
				// требование важнее «плюса»; уровень берём наибольший
				prev := &v.Requirements[i]
				if sectionRank(req.Section) > sectionRank(prev.Section) {
					prev.Section, prev.Evidence = req.Section, req.Evidence
				}
				if req.Level > prev.Level {
					prev.Level = req.Level
				}
				continue
			}
			found[id] = len(v.Requirements)
			v.Requirements = append(v.Requirements, req)
		}
		if len(skills) == 0 && (lineSection == sectionRequired) && utf8.RuneCountInString(line) <= 160 &&
			containsAny(strings.ToLower(line), []string{"образован", "гражданств", "график", "готовность к", "командировк", "права категории", "медкниж", "студент", "выпускник"}) {
			v.Other = append(v.Other, line)
		}
	}
	v.Unknown = unknownTerms(cat, text, lines)
	return v
}

// stripHeaderWords убирает из строки названия разделов («Требования:», «Условия:»): в справочнике
// они могут быть синонимами навыков («требования» → бизнес-анализ) и давать ложные совпадения.
func stripHeaderWords(line string) string {
	l := strings.ToLower(strings.ReplaceAll(line, "ё", "е"))
	for _, h := range sectionHeaders {
		for _, k := range h.keys {
			l = strings.ReplaceAll(l, k, " ")
		}
	}
	return l
}

func sectionRank(s string) int {
	switch s {
	case sectionRequired:
		return 3
	case sectionDuties:
		return 2
	case sectionNice:
		return 1
	}
	return 0
}

// unknownTerms — латинские названия инструментов из требований, которых нет в справочнике.
func unknownTerms(cat *matching.Catalog, text string, lines []string) []string {
	seen := map[string]bool{}
	var out []string
	section := sectionNone
	for _, raw := range lines {
		line := strings.TrimSpace(reBullet.ReplaceAllString(raw, ""))
		if sec, ok := detectSection(line); ok {
			section = sec
		}
		if section == sectionOffer {
			continue
		}
		terms := reLatinTerm.FindAllString(line, -1)
		skipNext := false
		for i, term := range terms {
			if skipNext {
				skipNext = false
				continue
			}
			term = strings.Trim(term, ".-")
			// двухсловные синонимы справочника: «Power BI», «Google Sheets»
			if i+1 < len(terms) {
				if _, ok := cat.NormalizeSkill(term + " " + strings.Trim(terms[i+1], ".-")); ok {
					skipNext = true
					continue
				}
			}
			key := strings.ToLower(term)
			if len([]rune(term)) < 2 || stopTerms[key] || seen[key] {
				continue
			}
			if _, ok := cat.NormalizeSkill(term); ok {
				continue
			}
			if len(cat.FindSkillsInText(term)) > 0 {
				continue
			}
			seen[key] = true
			out = append(out, term)
			if len(out) == 10 {
				return out
			}
		}
	}
	return out
}

func parseSalary(text string) (from, to int) {
	num := func(a, b string) int {
		n, _ := strconv.Atoi(a + b)
		return n
	}
	plausible := func(n int) bool { return n >= 10000 && n <= 2000000 }
	if m := reRange.FindStringSubmatch(text); m != nil {
		// вилка «от–до» принимается, только если оба конца похожи на зарплату и идут по порядку
		if a, b := num(m[1], m[2]), num(m[3], m[4]); plausible(a) && plausible(b) && a <= b {
			return a, b
		}
	}
	for _, m := range reSalary.FindAllStringSubmatch(text, 4) {
		digits := strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, m[2])
		n, _ := strconv.Atoi(digits)
		if n < 1000 { // «80 тыс»
			n *= 1000
		}
		if !plausible(n) {
			continue
		}
		if strings.EqualFold(m[1], "до") {
			to = n
		} else if from == 0 {
			from = n
		} else if to == 0 && n > from {
			to = n
		}
	}
	if from > 0 && to > 0 && from > to { // «до 50 000 … от 80 000» — вилки нет, оставляем нижнюю границу
		to = 0
	}
	return from, to
}

var vacancyAskPhrases = []string{"разбери ваканси", "разбор ваканси", "вот ваканси", "посмотри ваканси", "подхожу ли я",
	"подойду ли я", "оцени ваканси", "что скажешь про ваканси"}

// looksLikeVacancy — реплика в чате похожа на вставленный текст вакансии.
func looksLikeVacancy(text string) bool {
	n := utf8.RuneCountInString(text)
	t := strings.ToLower(strings.ReplaceAll(text, "ё", "е"))
	asked := containsAny(t, vacancyAskPhrases)
	markers := 0
	for _, k := range []string{"требования", "обязанности", "условия", "мы ищем", "мы предлагаем", "опыт работы", "будет плюсом", "задачи:", "ваканси", "зарплат", "график", "откликнуться", "резюме"} {
		if strings.Contains(t, k) {
			markers++
		}
	}
	return (asked && n >= 120) || (n >= 300 && markers >= 2)
}
