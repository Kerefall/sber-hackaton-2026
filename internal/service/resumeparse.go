package service

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/pulse/career-assistant/internal/matching"
)

// Разбор резюме студента правилами: навыки с оценкой уровня, образование, город, опыт и проекты.
// Уровни из резюме — это самооценка, поэтому они ограничены «уверенным» (3): подтверждённые
// уровни дают тесты и пройденные курсы.

const (
	resSkills     = "skills"
	resEducation  = "education"
	resExperience = "experience"
	resProjects   = "projects"
	resAbout      = "about"
	resCourses    = "courses"
	resContacts   = "contacts"
	resOther      = ""
	maxResumeSelf = 3.0
)

var resumeHeaders = []struct {
	section string
	keys    []string
}{
	{resSkills, []string{"ключевые навыки", "навыки", "технические навыки", "профессиональные навыки", "skills", "стек", "технологии", "инструменты", "владение"}},
	{resEducation, []string{"образование", "education", "учеба", "обучение в вузе"}},
	{resExperience, []string{"опыт работы", "опыт", "стажировки", "стажировка", "experience", "work experience", "места работы"}},
	{resProjects, []string{"проекты", "pet-проекты", "пет-проекты", "портфолио", "projects", "учебные проекты", "достижения", "хакатоны"}},
	{resCourses, []string{"курсы", "дополнительное образование", "сертификаты", "повышение квалификации", "courses", "certificates"}},
	{resAbout, []string{"о себе", "обо мне", "about me", "summary", "цель", "желаемая должность"}},
	{resContacts, []string{"контакты", "контактная информация", "contacts"}},
}

var (
	reURL          = regexp.MustCompile(`https?://[^\s,;)]+|(?:github\.com|gitlab\.com|behance\.net|t\.me|disk\.yandex\.ru)/[^\s,;)]+`)
	reEmail        = regexp.MustCompile(`[\w.+-]+@[\w-]+\.[\w.]+`)
	rePhone        = regexp.MustCompile(`(?:\+7|8)[\s(-]*\d{3}[\s)-]*\d{3}[\s-]*\d{2}[\s-]*\d{2}`)
	reResumeCourse = regexp.MustCompile(`(?i)(\d)\s*(?:-?(?:й|ой|ий))?\s*курс`)
	reCity         = regexp.MustCompile(`(?i)(?:^|\s)(?:город|г\.|проживание|location)\s*:?\s*([А-ЯЁ][а-яё]+(?:[- ][А-ЯЁ][а-яё]+)?)`)
	reUniversity   = regexp.MustCompile(`(?i)(университет|институт|академи|вуз|высшая школа|колледж|мгу|спбгу|вшэ|мфти|мифи|бауманк|итмо|урфу|кфу|нгу|томский)`)
	reSpecialty    = regexp.MustCompile(`(?i)(?:направление|специальность|программа)(?: подготовки)?\s*:?\s*[«"]?([^«»"\n,;]{3,80})`)
	reFaculty      = regexp.MustCompile(`(?i)(факультет[^,;\n]{2,60}|институт [^,;\n]{2,60})`)
)

type ParsedResumeSkill struct {
	Skill    string  `json:"skill"`
	Level    float64 `json:"level"`
	Evidence string  `json:"evidence"`
}

type ParsedResumeProject struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	URL         string `json:"url,omitempty"`
}

type ParsedResume struct {
	Skills     []ParsedResumeSkill   `json:"skills"`
	University string                `json:"university,omitempty"`
	Faculty    string                `json:"faculty,omitempty"`
	Specialty  string                `json:"specialty,omitempty"`
	CourseYear int                   `json:"course_year,omitempty"`
	City       string                `json:"city,omitempty"`
	About      string                `json:"about,omitempty"`
	Experience []string              `json:"experience"`
	Projects   []ParsedResumeProject `json:"projects"`
	Unknown    []string              `json:"unknown_terms"`
}

func detectResumeSection(line string) (string, bool) {
	l := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(line, "ё", "е")))
	l = strings.TrimSpace(reBullet.ReplaceAllString(l, ""))
	short := utf8.RuneCountInString(l) <= 40 || strings.HasSuffix(l, ":")
	if !short {
		return "", false
	}
	l = strings.TrimRight(l, ": ")
	for _, h := range resumeHeaders {
		for _, k := range h.keys {
			if l == k || strings.HasPrefix(l, k+":") || strings.HasPrefix(l, k+" ") && utf8.RuneCountInString(l) <= len([]rune(k))+15 {
				return h.section, true
			}
		}
	}
	return "", false
}

// skillLineLevel — уровень навыка по формулировке строки резюме.
func skillLineLevel(line string) float64 {
	l := strings.ToLower(strings.ReplaceAll(line, "ё", "е"))
	switch {
	case containsAny(l, []string{"продвинут", "глубок", "эксперт", "свободно", "fluent", "advanced", "c1", "c2"}):
		return 3
	case containsAny(l, []string{"уверенн", "хорош", "опыт работы", "использую в работе", "b2", "upper"}):
		return 3
	case containsAny(l, []string{"базов", "начальн", "знаком", "изучаю", "основы", "basic", "a1", "a2", "учебн"}):
		return 1.5
	}
	return 2
}

// ParseResume разбирает текст резюме правилами.
func ParseResume(cat *matching.Catalog, text string) ParsedResume {
	var r ParsedResume
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	section := resOther
	bySkill := map[string]int{}
	var clean []string
	var about []string
	for _, raw := range lines {
		line := strings.TrimSpace(reBullet.ReplaceAllString(raw, ""))
		if line == "" {
			continue
		}
		if sec, ok := detectResumeSection(line); ok {
			section = sec
			// «Навыки: SQL, Python» — заголовок и содержимое в одной строке
			if i := strings.Index(line, ":"); i < 0 || strings.TrimSpace(line[i+1:]) == "" {
				continue
			}
			line = strings.TrimSpace(line[strings.Index(line, ":")+1:])
		}
		urls := reURL.FindAllString(line, -1)
		noLinks := rePhone.ReplaceAllString(reEmail.ReplaceAllString(reURL.ReplaceAllString(line, " "), " "), " ")
		clean = append(clean, noLinks)

		if r.City == "" {
			if m := reCity.FindStringSubmatch(line); m != nil {
				r.City = m[1]
			}
		}
		if r.CourseYear == 0 {
			if m := reResumeCourse.FindStringSubmatch(line); m != nil {
				if y, _ := strconv.Atoi(m[1]); y >= 1 && y <= 6 {
					r.CourseYear = y
				}
			}
		}
		if section == resEducation || reUniversity.MatchString(line) && section != resExperience && section != resProjects {
			if r.University == "" && reUniversity.MatchString(line) {
				r.University = strings.TrimSpace(strings.Split(reResumeCourse.ReplaceAllString(line, ""), ",")[0])
				r.University = strings.Trim(r.University, " .,-–—")
			}
			if r.Faculty == "" {
				if m := reFaculty.FindString(line); m != "" && !strings.EqualFold(m, r.University) {
					r.Faculty = strings.TrimSpace(m)
				}
			}
			if r.Specialty == "" {
				if m := reSpecialty.FindStringSubmatch(line); m != nil {
					r.Specialty = strings.Trim(strings.TrimSpace(m[1]), ".")
				}
			}
		}
		switch section {
		case resExperience:
			if utf8.RuneCountInString(line) >= 8 && len(r.Experience) < 8 {
				r.Experience = append(r.Experience, truncate(noLinks, 200))
			}
		case resProjects:
			if utf8.RuneCountInString(line) >= 5 && len(r.Projects) < 8 {
				title, desc := line, ""
				for _, sep := range []string{" — ", " – ", " - ", ": "} {
					if i := strings.Index(line, sep); i > 0 {
						title, desc = line[:i], line[i+len(sep):]
						break
					}
				}
				p := ParsedResumeProject{Title: truncate(strings.TrimSpace(reURL.ReplaceAllString(title, "")), 120),
					Description: truncate(strings.TrimSpace(reURL.ReplaceAllString(desc, "")), 400)}
				if len(urls) > 0 {
					p.URL = urls[0]
					if !strings.HasPrefix(p.URL, "http") {
						p.URL = "https://" + p.URL
					}
				}
				if p.Title != "" {
					r.Projects = append(r.Projects, p)
				}
			}
		case resAbout:
			about = append(about, noLinks)
		}
		if section == resContacts {
			continue
		}
		lvl := skillLineLevel(line)
		for _, id := range cat.FindSkillsInText(noLinks) {
			if i, ok := bySkill[id]; ok {
				r.Skills[i].Level = max(r.Skills[i].Level, lvl)
				continue
			}
			bySkill[id] = len(r.Skills)
			r.Skills = append(r.Skills, ParsedResumeSkill{Skill: id, Level: lvl, Evidence: truncate(noLinks, 160)})
		}
	}
	for i := range r.Skills {
		r.Skills[i].Level = min(r.Skills[i].Level, maxResumeSelf)
	}
	r.About = truncate(strings.Join(about, " "), 500)
	r.Unknown = unknownTerms(cat, strings.Join(clean, "\n"), clean)
	if r.Experience == nil {
		r.Experience = []string{}
	}
	if r.Projects == nil {
		r.Projects = []ParsedResumeProject{}
	}
	return r
}

var resumeAskPhrases = []string{"мое резюме", "моё резюме", "вот резюме", "разбери резюме", "разбери мое резюме", "посмотри резюме", "мое cv", "моё cv", "вот cv", "загрузи резюме", "добавь из резюме"}

// looksLikeResume — реплика похожа на вставленное резюме студента (а не на вакансию).
func looksLikeResume(text string) bool {
	n := utf8.RuneCountInString(text)
	t := strings.ToLower(strings.ReplaceAll(text, "ё", "е"))
	if containsAny(t, resumeAskPhrases) && n >= 150 {
		return true
	}
	markers := 0
	for _, k := range []string{"образование", "навыки", "о себе", "контакты", "проекты", "курс", "университет", "институт", "github", "портфолио", "желаемая должность", "опыт работы"} {
		if strings.Contains(t, k) {
			markers++
		}
	}
	vac := 0
	for _, k := range []string{"требования", "обязанности", "мы предлагаем", "условия", "будет плюсом", "мы ищем", "откликнуться"} {
		if strings.Contains(t, k) {
			vac++
		}
	}
	return n >= 250 && markers >= 3 && vac == 0
}
