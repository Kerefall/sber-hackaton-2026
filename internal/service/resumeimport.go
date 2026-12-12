package service

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/llm"
	"github.com/pulse/career-assistant/internal/matching"
	"github.com/pulse/career-assistant/internal/semantic"
)

const (
	resumeMinText = 150
	resumeMaxText = 15000
)

type ResumeImportInput struct {
	Text string `json:"text"`
	// Apply — сразу записать найденное в профиль и портфолио. Без него — только предпросмотр.
	Apply bool `json:"apply"`
}

type ResumeImportSkill struct {
	Skill    string  `json:"skill"`
	Name     string  `json:"name"`
	Soft     bool    `json:"soft"`
	Level    float64 `json:"level"`   // уровень по резюме (не выше 3 — это самооценка)
	Current  float64 `json:"current"` // уровень сейчас (профиль, тесты, курсы)
	Action   string  `json:"action"`  // add | raise | keep
	Evidence string  `json:"evidence,omitempty"`
}

type ResumeImport struct {
	Skills       []ResumeImportSkill                   `json:"skills"`
	Fields       map[string]string                     `json:"fields"` // что заполним в профиле (только пустые поля)
	Experience   []string                              `json:"experience"`
	Projects     []ParsedResumeProject                 `json:"projects"`
	Unknown      []string                              `json:"unknown_terms"`
	UnknownHints map[string][]semantic.SkillSuggestion `json:"unknown_hints,omitempty"`
	Source       string                                `json:"source"` // rules | llm+rules
	Applied      bool                                  `json:"applied"`
	Changes      []string                              `json:"changes"`
	Summary      string                                `json:"summary"`
}

// ImportResume разбирает резюме студента. В режиме предпросмотра ничего не меняет;
// с apply=true добавляет новые навыки, повышает заниженные (но не выше самооценки 3),
// заполняет пустые поля профиля, дописывает опыт и переносит проекты в портфолио.
func (s *Service) ImportResume(ctx context.Context, userID string, in ResumeImportInput) (*ResumeImport, error) {
	text := strings.TrimSpace(in.Text)
	if n := utf8.RuneCountInString(text); n < resumeMinText || n > resumeMaxText {
		return nil, fmt.Errorf("%w: вставь текст резюме целиком (от %d до %d символов)", domain.ErrValidation, resumeMinText, resumeMaxText)
	}
	if !utf8.ValidString(text) {
		return nil, fmt.Errorf("%w: текст должен быть в кодировке UTF-8", domain.ErrValidation)
	}
	// разбор вызывает LLM — общий лимит с сообщениями чата
	if !s.limiter.Allow(ctx, userID) {
		return nil, domain.ErrRateLimited
	}
	cat, p, skills, _, err := s.studentContext(ctx, userID)
	if err != nil {
		return nil, err
	}
	pr := s.parseResume(ctx, cat, text, userID)
	if len(pr.pr.Skills) == 0 && pr.pr.University == "" && len(pr.pr.Experience) == 0 && len(pr.pr.Projects) == 0 {
		return nil, fmt.Errorf("%w: не нашёл в тексте ни навыков, ни образования, ни опыта — похоже, это не резюме", domain.ErrValidation)
	}
	res := planResumeImport(cat, p, skills, pr.pr)
	res.Source = pr.source
	if len(res.Unknown) > 0 {
		res.UnknownHints = strongHints(s.suggestSkills(ctx, res.Unknown))
	}
	if !in.Apply {
		res.Summary = resumeImportSummary(res, false)
		return res, nil
	}
	if err := s.applyResumeImport(ctx, userID, res); err != nil {
		return nil, err
	}
	res.Applied = true
	res.Summary = resumeImportSummary(res, true)
	return res, nil
}

type parsedWithSource struct {
	pr     ParsedResume
	source string
}

func (s *Service) parseResume(ctx context.Context, cat *matching.Catalog, text, userID string) parsedWithSource {
	pr := ParseResume(cat, text)
	lr, err := s.llmResume(ctx, cat, text, userID)
	switch {
	case err == nil:
		return parsedWithSource{mergeResume(pr, lr), "llm+rules"}
	case errors.Is(err, llm.ErrUnsupported):
	default:
		s.log.Warn("llm resume parse failed, using rules", "err", err)
	}
	return parsedWithSource{pr, "rules"}
}

// planResumeImport — чистая функция: что именно изменится в профиле.
func planResumeImport(cat *matching.Catalog, p *domain.StudentProfile, skills map[string]float64, pr ParsedResume) *ResumeImport {
	res := &ResumeImport{Fields: map[string]string{}, Experience: []string{}, Projects: pr.Projects, Unknown: pr.Unknown, Changes: []string{}}
	if res.Unknown == nil {
		res.Unknown = []string{}
	}
	verified := map[string]bool{}
	for _, sk := range p.Skills {
		verified[sk.Skill] = sk.Source == VerifiedSource
	}
	for _, sk := range pr.Skills {
		cur := skills[sk.Skill]
		it := ResumeImportSkill{Skill: sk.Skill, Name: cat.SkillName(sk.Skill), Soft: cat.IsSoft(sk.Skill), Level: sk.Level, Current: cur, Evidence: sk.Evidence}
		switch {
		case verified[sk.Skill]:
			it.Action = "keep" // уровень подтверждён задачами — резюме (самооценка) его не меняет
		case cur == 0:
			it.Action = "add"
		case sk.Level > cur:
			it.Action = "raise"
		default:
			it.Action = "keep"
		}
		res.Skills = append(res.Skills, it)
	}
	order := map[string]int{"add": 0, "raise": 1, "keep": 2}
	sort.SliceStable(res.Skills, func(a, b int) bool { return order[res.Skills[a].Action] < order[res.Skills[b].Action] })
	if res.Skills == nil {
		res.Skills = []ResumeImportSkill{}
	}
	fill := func(key, cur, val string) {
		if cur == "" && val != "" {
			res.Fields[key] = val
		}
	}
	fill("university", p.University, pr.University)
	fill("faculty", p.Faculty, pr.Faculty)
	fill("specialty", p.Specialty, pr.Specialty)
	fill("city", p.City, pr.City)
	fill("about", p.About, pr.About)
	if p.CourseYear == 0 && pr.CourseYear > 0 {
		res.Fields["course_year"] = fmt.Sprint(pr.CourseYear)
	}
	for _, e := range pr.Experience {
		if !containsFold(p.Experience, e) {
			res.Experience = append(res.Experience, e)
		}
	}
	return res
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(strings.TrimSpace(x), strings.TrimSpace(s)) {
			return true
		}
	}
	return false
}

func (s *Service) applyResumeImport(ctx context.Context, userID string, res *ResumeImport) error {
	_, err := s.mutateProfile(ctx, userID, func(p *domain.StudentProfile) error {
		for _, sk := range res.Skills {
			if sk.Action == "keep" {
				continue
			}
			found := false
			for i := range p.Skills {
				if p.Skills[i].Skill == sk.Skill {
					found = true
					if sk.Level > p.Skills[i].Level {
						p.Skills[i].Level, p.Skills[i].Source = sk.Level, "resume"
					}
				}
			}
			if !found {
				p.Skills = append(p.Skills, domain.SkillLevel{Skill: sk.Skill, Level: sk.Level, Source: "resume"})
			}
			verb := "добавлен"
			if sk.Action == "raise" {
				verb = "повышен"
			}
			res.Changes = append(res.Changes, fmt.Sprintf("навык «%s» %s (уровень %s)", sk.Name, verb, lvl(sk.Level)))
		}
		for k, v := range res.Fields {
			switch k {
			case "university":
				p.University = v
			case "faculty":
				p.Faculty = v
			case "specialty":
				p.Specialty = v
			case "city":
				p.City = v
			case "about":
				p.About = v
			case "course_year":
				fmt.Sscan(v, &p.CourseYear)
			}
			res.Changes = append(res.Changes, "заполнено поле "+k)
		}
		for _, e := range res.Experience {
			p.Experience = append(p.Experience, e)
		}
		if n := len(res.Experience); n > 0 {
			res.Changes = append(res.Changes, fmt.Sprintf("добавлен опыт (%d)", n))
		}
		return nil
	})
	if err != nil {
		return err
	}
	added := 0
	for _, pj := range res.Projects {
		h := sha1.Sum([]byte(strings.ToLower(pj.Title)))
		ok, err := s.store.AddPortfolioItem(ctx, &domain.PortfolioItem{UserID: userID, Kind: "project", Title: pj.Title, Description: pj.Description,
			URL: pj.URL, Source: "resume", RefKind: "resume", RefID: hex.EncodeToString(h[:8]), OccurredAt: time.Now()})
		if err != nil {
			return err
		}
		if ok {
			added++
		}
	}
	if added > 0 {
		res.Changes = append(res.Changes, fmt.Sprintf("в портфолио добавлено проектов: %d", added))
	}
	return nil
}

func resumeImportSummary(r *ResumeImport, applied bool) string {
	var add, raise []string
	for _, s := range r.Skills {
		switch s.Action {
		case "add":
			add = append(add, s.Name)
		case "raise":
			raise = append(raise, s.Name)
		}
	}
	var b strings.Builder
	if applied {
		b.WriteString("Перенёс резюме в профиль.")
	} else {
		b.WriteString("Разобрал резюме — вот что можно перенести в профиль.")
	}
	if len(add) > 0 {
		fmt.Fprintf(&b, "\n\nНовые навыки: %s.", strings.Join(add, ", "))
	}
	if len(raise) > 0 {
		fmt.Fprintf(&b, "\nПовысить уровень: %s.", strings.Join(raise, ", "))
	}
	if len(r.Fields) > 0 {
		names := map[string]string{"university": "вуз", "faculty": "факультет", "specialty": "специальность", "city": "город", "about": "о себе", "course_year": "курс"}
		var f []string
		for _, k := range []string{"university", "faculty", "specialty", "course_year", "city", "about"} {
			if v, ok := r.Fields[k]; ok {
				f = append(f, names[k]+": "+strings.TrimRight(truncate(v, 60), ".!? "))
			}
		}
		fmt.Fprintf(&b, "\nПоля профиля: %s.", strings.Join(f, "; "))
	}
	if len(r.Experience) > 0 {
		fmt.Fprintf(&b, "\nОпыт: %d %s.", len(r.Experience), plural(len(r.Experience), "запись", "записи", "записей"))
	}
	if len(r.Projects) > 0 {
		fmt.Fprintf(&b, "\nПроекты для портфолио: %d.", len(r.Projects))
	}
	if len(r.Unknown) > 0 {
		fmt.Fprintf(&b, "\nНе нашёл в справочнике: %s — их можно указать в описании проектов.", strings.Join(r.Unknown, ", "))
	}
	b.WriteString("\n\nУровни из резюме я считаю самооценкой и ставлю не выше «уверенного». Подтвердить уровень можно тестом или курсом.")
	return b.String()
}

// ---------- LLM ----------

type llmResumeOut struct {
	Skills []struct {
		Skill string `json:"skill"`
		Level int    `json:"level"`
	} `json:"skills"`
	University string   `json:"university"`
	Faculty    string   `json:"faculty"`
	Specialty  string   `json:"specialty"`
	CourseYear int      `json:"course_year"`
	City       string   `json:"city"`
	Experience []string `json:"experience"`
	Projects   []struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		URL         string `json:"url"`
	} `json:"projects"`
}

const promptResumeParse = `Ты разбираешь резюме студента для карьерной платформы. Верни строго JSON по схеме.
skills — только навыки из справочника (id), которые прямо подтверждаются текстом; level 1–3: 1 — изучает/базово, 2 — применял, 3 — уверенно/с опытом.
university, faculty, specialty, course_year (1–6, 0 если не указан), city — как в тексте, пустая строка если нет.
experience — места работы и стажировки одной строкой каждое («Компания, роль, период: что делал»).
projects — проекты с кратким описанием и ссылкой, если есть.
Не придумывай ничего, чего нет в тексте. Контакты (телефон, почту) не возвращай.`

func (s *Service) llmResume(ctx context.Context, cat *matching.Catalog, text, userID string) (*llmResumeOut, error) {
	ids := make([]string, 0, len(cat.Skills))
	for id := range cat.Skills {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var list strings.Builder
	for _, id := range ids {
		fmt.Fprintf(&list, "%s — %s\n", id, cat.Skills[id].Name)
	}
	str := map[string]any{"type": "string"}
	schema := obj(map[string]any{
		"skills": map[string]any{"type": "array", "items": obj(map[string]any{
			"skill": map[string]any{"type": "string", "enum": ids}, "level": map[string]any{"type": "integer", "enum": []int{1, 2, 3}}})},
		"university": str, "faculty": str, "specialty": str, "city": str,
		"course_year": map[string]any{"type": "integer"},
		"experience":  map[string]any{"type": "array", "items": str},
		"projects":    map[string]any{"type": "array", "items": obj(map[string]any{"title": str, "description": str, "url": str})},
	})
	// контакты модели не нужны: вырезаем почту и телефон до отправки
	clean := rePhone.ReplaceAllString(reEmail.ReplaceAllString(text, "[email]"), "[телефон]")
	req := llm.Request{SystemStatic: promptResumeParse, SystemDynamic: "СПРАВОЧНИК НАВЫКОВ (id — название):\n" + list.String(),
		Purpose: "resume_parse", Effort: "low", MaxTokens: 3000, UserID: userID,
		Messages: []llm.Message{{Role: "user", Content: "РЕЗЮМЕ:\n" + clean}}}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	raw, _, err := s.llm.CompleteJSON(ctx, req, schema)
	if err != nil {
		return nil, err
	}
	var out llmResumeOut
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// mergeResume: навыки — объединение (уровень по правилам в приоритете, он ограничен самооценкой),
// поля — из правил, а пустые дополняются ответом модели.
func mergeResume(pr ParsedResume, lr *llmResumeOut) ParsedResume {
	idx := map[string]bool{}
	for _, s := range pr.Skills {
		idx[s.Skill] = true
	}
	for _, s := range lr.Skills {
		if s.Skill == "" || idx[s.Skill] {
			continue
		}
		idx[s.Skill] = true
		pr.Skills = append(pr.Skills, ParsedResumeSkill{Skill: s.Skill, Level: min(float64(max(s.Level, 1)), maxResumeSelf), Evidence: "по смыслу текста"})
	}
	set := func(dst *string, v string) {
		if *dst == "" {
			*dst = strings.TrimSpace(v)
		}
	}
	set(&pr.University, lr.University)
	set(&pr.Faculty, lr.Faculty)
	set(&pr.Specialty, lr.Specialty)
	set(&pr.City, lr.City)
	if pr.CourseYear == 0 && lr.CourseYear >= 1 && lr.CourseYear <= 6 {
		pr.CourseYear = lr.CourseYear
	}
	// у модели опыт и проекты обычно аккуратнее сформулированы — берём их, если правила нашли меньше
	if len(lr.Experience) > len(pr.Experience) {
		pr.Experience = nil
		for _, e := range lr.Experience {
			if e = strings.TrimSpace(e); e != "" && len(pr.Experience) < 8 {
				pr.Experience = append(pr.Experience, truncate(e, 200))
			}
		}
	}
	if len(lr.Projects) > len(pr.Projects) {
		pr.Projects = nil
		for _, p := range lr.Projects {
			if strings.TrimSpace(p.Title) == "" || len(pr.Projects) >= 8 {
				continue
			}
			u := strings.TrimSpace(p.URL)
			if u != "" && !strings.HasPrefix(u, "http") {
				u = "https://" + u
			}
			pr.Projects = append(pr.Projects, ParsedResumeProject{Title: truncate(p.Title, 120), Description: truncate(p.Description, 400), URL: u})
		}
	}
	return pr
}

// resumeImportBlock — факты для LLM: что перенесено из резюме (ответ должен пересказать именно их).
func resumeImportBlock(r *ResumeImport) string {
	var b strings.Builder
	b.WriteString("\n\nСТУДЕНТ ВСТАВИЛ СВОЁ РЕЗЮМЕ. Оно уже перенесено в профиль (это сделал движок, не ты). Перенесено:\n")
	for _, c := range r.Changes {
		b.WriteString("- " + c + "\n")
	}
	if len(r.Unknown) > 0 {
		b.WriteString("Не найдено в справочнике: " + strings.Join(r.Unknown, ", ") + "\n")
	}
	b.WriteString("Кратко и тепло перескажи, что добавлено (только из списка выше), отметь 1–2 сильные стороны резюме, " +
		"предложи одно улучшение (например, ссылку на проект) и спроси, пересобрать ли подбор ролей и траектории. " +
		"Уровни из резюме — самооценка, предложи подтвердить их тестом или курсом.\n")
	return b.String()
}
