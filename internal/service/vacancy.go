package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/llm"
	"github.com/pulse/career-assistant/internal/matching"
	"github.com/pulse/career-assistant/internal/semantic"
)

// Разбор вакансии: студент вставляет текст понравившейся вакансии (или выбирает вакансию из каталога),
// а ассистент показывает, что из требований он уже закрывает, чего не хватает, какие курсы платформы
// это закроют и за сколько недель, и какие похожие стажировки есть на платформе.

const (
	vacancyMinText = 80
	vacancyMaxText = 12000
)

// VacancyInput — текст вакансии или id вакансии из каталога.
type VacancyInput struct {
	Text      string `json:"text"`
	VacancyID string `json:"vacancy_id"`
}

// VacancyRequirement — одно требование вакансии против уровня студента.
type VacancyRequirement struct {
	Skill    string  `json:"skill"`
	Name     string  `json:"name"`
	Soft     bool    `json:"soft"`
	Required float64 `json:"required"`
	Current  float64 `json:"current"`
	Status   string  `json:"status"`  // have | partial | missing
	Section  string  `json:"section"` // required | duties | nice
	Evidence string  `json:"evidence,omitempty"`
}

// VacancyMatch — похожая вакансия из каталога и насколько студент ей уже соответствует.
type VacancyMatch struct {
	ID         string  `json:"id"`
	Title      string  `json:"title"`
	Company    string  `json:"company"`
	Level      string  `json:"level"`
	URL        string  `json:"url"`
	Similarity float64 `json:"similarity"` // насколько похожа на разбираемую (0..1)
	Coverage   float64 `json:"coverage"`   // насколько студент уже подходит под неё (0..1)
}

// VacancyAnalysis — итог разбора.
type VacancyAnalysis struct {
	Title       string `json:"title"`
	Company     string `json:"company,omitempty"`
	Level       string `json:"level"`
	Experience  int    `json:"experience_years"`
	Format      string `json:"format"`
	SalaryFrom  int    `json:"salary_from"`
	SalaryTo    int    `json:"salary_to"`
	FromCatalog bool   `json:"from_catalog"`
	Source      string `json:"source"` // rules | llm+rules | catalog

	Role         *RoleRank            `json:"role,omitempty"` // ближайшая роль каталога
	Requirements []VacancyRequirement `json:"requirements"`
	// Match — насколько студент закрывает обязательные требования (0..1, с учётом уровней);
	// MatchAll — с учётом «будет плюсом».
	Match    float64 `json:"match"`
	MatchAll float64 `json:"match_all"`
	Verdict  string  `json:"verdict"` // apply | almost | grow
	Summary  string  `json:"summary"`

	Courses      []CompareCourse                       `json:"courses"`
	CourseHours  int                                   `json:"course_hours"`
	WeeksToReady int                                   `json:"weeks_to_ready"`
	Uncovered    []string                              `json:"uncovered_gaps"`
	Unknown      []string                              `json:"unknown_terms"` // инструменты не из справочника
	UnknownHints map[string][]semantic.SkillSuggestion `json:"unknown_hints,omitempty"`
	Other        []string                              `json:"other_requirements"`
	Advice       []string                              `json:"advice"`
	Similar      []VacancyMatch                        `json:"similar_vacancies"`
	Events       []CompareRef                          `json:"events"`
	WeeklyHours  int                                   `json:"weekly_hours"`
}

// AnalyzeVacancy — разбор для студента (эндпоинт и чат).
func (s *Service) AnalyzeVacancy(ctx context.Context, userID string, in VacancyInput) (*VacancyAnalysis, error) {
	cat, p, skills, _, err := s.studentContext(ctx, userID)
	if err != nil {
		return nil, err
	}
	if id := strings.TrimSpace(in.VacancyID); id != "" {
		v := cat.Vacancy(id)
		if v == nil {
			return nil, domain.ErrNotFound
		}
		a := s.buildVacancyAnalysis(ctx, cat, p, skills, parsedFromCatalog(v), v.Title+". "+v.Description)
		a.FromCatalog, a.Source = true, "catalog"
		return a, nil
	}
	// разбор текста вызывает LLM — общий лимит с сообщениями чата
	if !s.limiter.Allow(ctx, userID) {
		return nil, domain.ErrRateLimited
	}
	text := strings.TrimSpace(in.Text)
	n := utf8.RuneCountInString(text)
	if n < vacancyMinText || n > vacancyMaxText {
		return nil, fmt.Errorf("%w: вставь текст вакансии целиком (от %d до %d символов) или передай vacancy_id", domain.ErrValidation, vacancyMinText, vacancyMaxText)
	}
	if !utf8.ValidString(text) {
		return nil, fmt.Errorf("%w: текст должен быть в кодировке UTF-8", domain.ErrValidation)
	}
	a, err := s.analyzeVacancyText(ctx, cat, p, skills, text, userID)
	if err != nil {
		return nil, fmt.Errorf("%w: не нашёл в тексте ни одного навыка из справочника — похоже, это не текст вакансии", domain.ErrValidation)
	}
	return a, nil
}

func parsedFromCatalog(v *domain.Vacancy) ParsedVacancy {
	pv := ParsedVacancy{Title: v.Title, Company: v.Company, Level: v.Level, Format: v.Format, SalaryFrom: v.SalaryFrom, SalaryTo: v.SalaryTo}
	for _, rs := range v.Skills {
		sec := sectionRequired
		if rs.Weight > 0 && rs.Weight < 0.5 {
			sec = sectionNice
		}
		pv.Requirements = append(pv.Requirements, ParsedRequirement{Skill: rs.Skill, Level: rs.Level, Section: sec})
	}
	return pv
}

func reqWeight(section string) float64 {
	switch section {
	case sectionRequired:
		return 1
	case sectionDuties:
		return 0.8
	case sectionNice:
		return 0.35
	}
	return 0.5
}

func (s *Service) buildVacancyAnalysis(ctx context.Context, cat *matching.Catalog, p *domain.StudentProfile, skills map[string]float64,
	pv ParsedVacancy, text string) *VacancyAnalysis {

	weekly := p.WeeklyHours
	if weekly <= 0 {
		weekly = 6
	}
	a := &VacancyAnalysis{Title: pv.Title, Company: pv.Company, Level: pv.Level, Experience: pv.Experience, Format: pv.Format,
		SalaryFrom: pv.SalaryFrom, SalaryTo: pv.SalaryTo, Requirements: []VacancyRequirement{}, Courses: []CompareCourse{},
		Uncovered: []string{}, Unknown: nonEmpty(pv.Unknown), Other: nonEmpty(pv.Other), Advice: []string{},
		Similar: []VacancyMatch{}, Events: []CompareRef{}, WeeklyHours: weekly}
	if a.Title == "" {
		a.Title = "Вакансия"
	}

	var gaps []domain.SkillGap
	var reqHave, reqTotal, allHave, allTotal float64
	for _, r := range pv.Requirements {
		cur := math.Round(skills[r.Skill]*10) / 10
		vr := VacancyRequirement{Skill: r.Skill, Name: cat.SkillName(r.Skill), Soft: cat.IsSoft(r.Skill), Required: r.Level,
			Current: cur, Section: r.Section, Evidence: r.Evidence}
		fit := 1.0
		if r.Level > 0 {
			fit = math.Min(cur/r.Level, 1)
		}
		switch {
		case fit >= 1:
			vr.Status = "have"
		case cur > 0:
			vr.Status = "partial"
		default:
			vr.Status = "missing"
		}
		w := reqWeight(r.Section)
		allHave += w * fit
		allTotal += w
		if r.Section != sectionNice {
			reqHave += w * fit
			reqTotal += w
		}
		if fit < 1 {
			gaps = append(gaps, domain.SkillGap{Skill: r.Skill, Name: vr.Name, Current: cur, Required: r.Level, Weight: w})
		}
		a.Requirements = append(a.Requirements, vr)
	}
	// сначала обязательное, внутри — сначала то, чего не хватает сильнее
	sort.SliceStable(a.Requirements, func(i, j int) bool {
		ri, rj := a.Requirements[i], a.Requirements[j]
		if (ri.Section == sectionNice) != (rj.Section == sectionNice) {
			return rj.Section == sectionNice
		}
		return ri.Required-ri.Current > rj.Required-rj.Current
	})
	if reqTotal > 0 {
		a.Match = math.Round(reqHave/reqTotal*100) / 100
	} else if allTotal > 0 {
		a.Match = math.Round(allHave/allTotal*100) / 100
	}
	if allTotal > 0 {
		a.MatchAll = math.Round(allHave/allTotal*100) / 100
	}
	switch {
	case a.Match >= 0.8:
		a.Verdict = "apply"
	case a.Match >= 0.5:
		a.Verdict = "almost"
	default:
		a.Verdict = "grow"
	}

	// курсы закрывают сначала обязательные разрывы
	sort.SliceStable(gaps, func(i, j int) bool {
		return gaps[i].Weight*(gaps[i].Required-gaps[i].Current) > gaps[j].Weight*(gaps[j].Required-gaps[j].Current)
	})
	covered := map[string]bool{}
	for _, c := range matching.PickCoursesFor(cat, gaps, p, 5) {
		cc := CompareCourse{ID: c.ID, Title: c.Title, Hours: c.Hours}
		for _, sk := range c.Covers {
			cc.Covers = append(cc.Covers, cat.SkillName(sk))
			covered[sk] = true
		}
		a.Courses = append(a.Courses, cc)
		a.CourseHours += c.Hours
	}
	for _, g := range gaps {
		if !covered[g.Skill] && g.Weight >= 0.8 {
			a.Uncovered = append(a.Uncovered, g.Name)
		}
	}
	if a.CourseHours > 0 {
		a.WeeksToReady = matching.WeeksFor(a.CourseHours, weekly)
	}

	if r := s.vacancyRole(ctx, cat, pv, text); r != nil {
		a.Role = r
		for _, e := range matching.PickEvents(cat, r.RoleID, gaps, 60*24*time.Hour, 2, p.Ratings) {
			at := e.StartsAt
			a.Events = append(a.Events, CompareRef{ID: e.ID, Title: e.Title, Subtitle: e.ExpertName, StartsAt: &at})
		}
	}
	a.Similar = nonEmpty(similarVacancies(cat, pv, a.Role, skills, 3))
	if len(a.Unknown) > 0 {
		a.UnknownHints = strongHints(s.suggestSkills(ctx, a.Unknown))
	}
	a.Advice = vacancyAdvice(a, gaps)
	a.Summary = vacancySummary(a)
	return a
}

// vacancyRole — ближайшая роль каталога: по совпадению навыков, названию и (если есть) смыслу текста.
func (s *Service) vacancyRole(ctx context.Context, cat *matching.Catalog, pv ParsedVacancy, text string) *RoleRank {
	need := map[string]float64{}
	for _, r := range pv.Requirements {
		need[r.Skill] = reqWeight(r.Section)
	}
	var sem map[string]float64
	if s.sem != nil && strings.TrimSpace(text) != "" {
		c, cancel := context.WithTimeout(ctx, semanticTimeout)
		if aff, err := s.sem.RoleAffinity(c, cat, truncate(text, 2000)); err == nil {
			sem = semantic.Rescale(aff, 0.02)
		}
		cancel()
	}
	var best *domain.JobRole
	bestScore := 0.0
	for i := range cat.Roles {
		r := &cat.Roles[i]
		var hit, total float64
		for _, rs := range r.Skills {
			w := rs.Weight
			if w <= 0 {
				w = 0.5
			}
			total += w
			if nw, ok := need[rs.Skill]; ok {
				hit += w * math.Min(1, nw+0.3)
			}
		}
		score := 0.0
		if total > 0 {
			score = hit / total
		}
		if pv.Title != "" && roleMentioned(pv.Title, r.Title) {
			score += 0.5
		}
		score += 0.3 * sem[r.ID]
		if score > bestScore {
			best, bestScore = r, score
		}
	}
	if best == nil || bestScore < 0.25 {
		return nil
	}
	return &RoleRank{RoleID: best.ID, Title: best.Title, Score: math.Round(math.Min(bestScore, 1)*100) / 100}
}

// similarVacancies — вакансии каталога с похожими требованиями (та же роль — бонус).
func similarVacancies(cat *matching.Catalog, pv ParsedVacancy, role *RoleRank, skills map[string]float64, limit int) []VacancyMatch {
	need := map[string]bool{}
	for _, r := range pv.Requirements {
		need[r.Skill] = true
	}
	var out []VacancyMatch
	for i := range cat.Vacancies {
		v := &cat.Vacancies[i]
		if v.Title == pv.Title && v.Company == pv.Company {
			continue // сама разбираемая вакансия из каталога
		}
		var inter, have, total float64
		for _, rs := range v.Skills {
			if need[rs.Skill] {
				inter++
			}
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
		}
		union := float64(len(need)) + float64(len(v.Skills)) - inter
		sim := 0.0
		if union > 0 {
			sim = inter / union
		}
		if role != nil && v.RoleID == role.RoleID {
			sim += 0.3
		}
		if sim < 0.15 {
			continue
		}
		cov := 0.0
		if total > 0 {
			cov = have / total
		}
		out = append(out, VacancyMatch{ID: v.ID, Title: v.Title, Company: v.Company, Level: v.Level, URL: v.URL,
			Similarity: math.Round(math.Min(sim, 1)*100) / 100, Coverage: math.Round(cov*100) / 100})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Similarity != out[j].Similarity {
			return out[i].Similarity > out[j].Similarity
		}
		return out[i].Coverage > out[j].Coverage
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// strongHints оставляет только уверенные подсказки (до двух на инструмент): слабая подсказка
// вроде «pandas → SQL» скорее запутает студента, чем поможет.
func strongHints(in map[string][]semantic.SkillSuggestion) map[string][]semantic.SkillSuggestion {
	out := map[string][]semantic.SkillSuggestion{}
	for term, list := range in {
		var keep []semantic.SkillSuggestion
		for _, s := range list {
			if s.Score >= 0.4 && len(keep) < 2 {
				keep = append(keep, s)
			}
		}
		if len(keep) > 0 {
			out[term] = keep
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func vacancyAdvice(a *VacancyAnalysis, gaps []domain.SkillGap) []string {
	var out []string
	switch a.Verdict {
	case "apply":
		out = append(out, "По навыкам ты закрываешь почти всё обязательное — откликайся. В сопроводительном письме покажи 1–2 учебных проекта, где применял эти навыки.")
	case "almost":
		if len(gaps) > 0 {
			out = append(out, fmt.Sprintf("Ты близко: главное, что стоит подтянуть, — %s. Откликнуться можно уже сейчас, честно написав, что сейчас это изучаешь.", gaps[0].Name))
		}
	default:
		out = append(out, "Пока разрыв заметный — это нормальная цель на 2–3 месяца. Начни с первого курса из списка и параллельно ищи стажировки попроще.")
	}
	if a.Experience >= 1 && a.Level != "internship" {
		out = append(out, fmt.Sprintf("Просят опыт от %d %s. Для студента опытом считаются стажировки, проекты на хакатонах и учебные проекты с реальными данными — опиши их в резюме как опыт.", a.Experience, yearsWord(a.Experience)))
	}
	if a.Level == "senior" || a.Level == "lead" {
		out = append(out, "Это вакансия для опытного специалиста. Используй её как ориентир, куда расти, а откликайся на стажировки и junior-позиции из похожих.")
	}
	if len(a.Unknown) > 0 {
		out = append(out, "Упомянуты инструменты, которых нет в нашем каталоге ("+strings.Join(a.Unknown[:min(4, len(a.Unknown))], ", ")+") — для старта хватит официальной документации и одного пет-проекта.")
	}
	if len(a.Uncovered) > 0 {
		if len(a.Uncovered) == 1 {
			out = append(out, "Для навыка «"+a.Uncovered[0]+"» на платформе пока нет курса — спроси карьерного консультанта, где его прокачать.")
		} else {
			out = append(out, "Для навыков «"+strings.Join(a.Uncovered, "», «")+"» на платформе пока нет курса — спроси карьерного консультанта, где их прокачать.")
		}
	}
	return out
}

func lvl(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func yearsWord(n int) string {
	switch {
	case n%10 == 1 && n%100 != 11:
		return "года"
	default:
		return "лет"
	}
}

func vacancySummary(a *VacancyAnalysis) string {
	var have, total int
	for _, r := range a.Requirements {
		if r.Section == sectionNice {
			continue
		}
		total++
		if r.Status == "have" {
			have++
		}
	}
	s := fmt.Sprintf("Ты закрываешь %d из %d ключевых требований (соответствие %d%%).", have, total, pct(a.Match))
	if a.WeeksToReady > 0 {
		s += fmt.Sprintf(" Недостающее можно подтянуть примерно за %d нед. по курсам платформы.", a.WeeksToReady)
	}
	return s
}

// VacancyText — разбор обычным текстом (ответ в чате без LLM).
func VacancyText(a *VacancyAnalysis) string {
	var b strings.Builder
	head := "Разобрал вакансию «" + a.Title + "»"
	if a.Company != "" {
		head += " (" + a.Company + ")"
	}
	b.WriteString(head + ". " + a.Summary + "\n")
	var have, partial, missing, nice []string
	for _, r := range a.Requirements {
		label := r.Name
		switch {
		case r.Section == sectionNice:
			nice = append(nice, label)
		case r.Status == "have":
			have = append(have, label)
		case r.Status == "partial":
			partial = append(partial, fmt.Sprintf("%s (%s из %s)", label, lvl(r.Current), lvl(r.Required)))
		default:
			missing = append(missing, label)
		}
	}
	if len(have) > 0 {
		b.WriteString("\n✓ Уже есть: " + strings.Join(have, ", "))
	}
	if len(partial) > 0 {
		b.WriteString("\n◐ Подтянуть: " + strings.Join(partial, ", "))
	}
	if len(missing) > 0 {
		b.WriteString("\n✗ Не хватает: " + strings.Join(missing, ", "))
	}
	if len(nice) > 0 {
		b.WriteString("\n+ Будет плюсом: " + strings.Join(nice, ", "))
	}
	b.WriteString("\n")
	if len(a.Courses) > 0 {
		b.WriteString("\nКурсы платформы, которые закроют разрыв:\n")
		for _, c := range a.Courses {
			b.WriteString(fmt.Sprintf("• «%s» — %d ч (%s)\n", c.Title, c.Hours, strings.Join(c.Covers, ", ")))
		}
	}
	if len(a.Similar) > 0 {
		b.WriteString("\nПохожие вакансии на платформе:\n")
		for _, v := range a.Similar {
			b.WriteString(fmt.Sprintf("• %s — %s: ты уже подходишь на %d%%\n", v.Title, v.Company, pct(v.Coverage)))
		}
	}
	if len(a.Advice) > 0 {
		b.WriteString("\n")
		for _, s := range a.Advice {
			b.WriteString(s + "\n")
		}
	}
	b.WriteString("\nСобрать траекторию под эту цель?")
	return b.String()
}

// vacancyBlock — разбор для системного промпта: LLM пересказывает посчитанное, не придумывая требований и курсов.
func vacancyBlock(a *VacancyAnalysis) string {
	return "\n\nСТУДЕНТ ПРИСЛАЛ ТЕКСТ ВАКАНСИИ. Ниже — разбор движка по каталогу платформы. Опирайся только на эти факты: " +
		"не придумывай требований, курсов и сроков. Ответь тепло и конкретно: что уже есть, что подтянуть в первую очередь и чем, " +
		"стоит ли откликаться сейчас; упомяни похожие вакансии платформы, если они есть. Не пересказывай вакансию целиком.\n" +
		VacancyText(a)
}

// ---------- LLM-разбор ----------

type llmVacancyOut struct {
	Title      string `json:"title"`
	Company    string `json:"company"`
	Level      string `json:"level"`
	Experience int    `json:"experience_years"`
	Required   []struct {
		Skill string `json:"skill"`
		Level int    `json:"level"`
	} `json:"required"`
	NiceToHave []string `json:"nice_to_have"`
	Other      []string `json:"other_requirements"`
}

func (s *Service) llmVacancy(ctx context.Context, cat *matching.Catalog, text, userID string) (*llmVacancyOut, error) {
	ids := make([]string, 0, len(cat.Skills))
	var list strings.Builder
	for id := range cat.Skills {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		fmt.Fprintf(&list, "%s — %s\n", id, cat.Skills[id].Name)
	}
	skill := map[string]any{"type": "string", "enum": ids}
	schema := obj(map[string]any{
		"title":            map[string]any{"type": "string"},
		"company":          map[string]any{"type": "string"},
		"level":            map[string]any{"type": "string", "enum": []string{"internship", "junior", "middle", "senior", "lead", "unknown"}},
		"experience_years": map[string]any{"type": "integer"},
		"required": map[string]any{"type": "array", "items": obj(map[string]any{
			"skill": skill, "level": map[string]any{"type": "integer", "enum": []int{1, 2, 3, 4, 5}}})},
		"nice_to_have":       map[string]any{"type": "array", "items": skill},
		"other_requirements": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
	})
	req := llm.Request{SystemStatic: promptVacancy, SystemDynamic: "СПРАВОЧНИК НАВЫКОВ (id — название):\n" + list.String(),
		Purpose: "vacancy", Effort: "low", MaxTokens: 3000, UserID: userID,
		Messages: []llm.Message{{Role: "user", Content: "ТЕКСТ ВАКАНСИИ:\n" + text}}}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	raw, _, err := s.llm.CompleteJSON(ctx, req, schema)
	if err != nil {
		return nil, err
	}
	var out llmVacancyOut
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// mergeVacancy объединяет разбор правилами и LLM: навыки — объединение (LLM находит перефразированные
// требования, правила — точные упоминания), уровень требования — больший из двух, раздел — более строгий.
func mergeVacancy(pv ParsedVacancy, lp *llmVacancyOut) ParsedVacancy {
	if t := strings.TrimSpace(lp.Title); t != "" && utf8.RuneCountInString(t) <= 120 {
		pv.Title = t
	}
	if c := strings.TrimSpace(lp.Company); c != "" && utf8.RuneCountInString(c) <= 80 {
		pv.Company = c
	}
	if pv.Level == "" && lp.Level != "unknown" {
		pv.Level = lp.Level
	}
	if pv.Experience == 0 && lp.Experience > 0 && lp.Experience <= 15 {
		pv.Experience = lp.Experience
	}
	idx := map[string]int{}
	for i, r := range pv.Requirements {
		idx[r.Skill] = i
	}
	for _, r := range lp.Required {
		lvl := clamp(float64(r.Level), 1, 5)
		if i, ok := idx[r.Skill]; ok {
			if sectionRank(sectionRequired) > sectionRank(pv.Requirements[i].Section) && pv.Requirements[i].Section != sectionNice {
				pv.Requirements[i].Section = sectionRequired
			}
			pv.Requirements[i].Level = math.Max(pv.Requirements[i].Level, lvl)
			continue
		}
		idx[r.Skill] = len(pv.Requirements)
		pv.Requirements = append(pv.Requirements, ParsedRequirement{Skill: r.Skill, Level: lvl, Section: sectionRequired})
	}
	for _, sk := range lp.NiceToHave {
		if _, ok := idx[sk]; ok {
			continue
		}
		idx[sk] = len(pv.Requirements)
		pv.Requirements = append(pv.Requirements, ParsedRequirement{Skill: sk, Level: levelForVacancy(pv.Level, pv.Experience) - 1, Section: sectionNice})
	}
	for _, o := range lp.Other {
		if o = strings.TrimSpace(o); o != "" && utf8.RuneCountInString(o) <= 160 && !contains(pv.Other, o) && len(pv.Other) < 6 {
			pv.Other = append(pv.Other, o)
		}
	}
	return pv
}

// analyzeVacancyText — разбор вакансии из реплики в чате (контекст студента уже загружен).
func (s *Service) analyzeVacancyText(ctx context.Context, cat *matching.Catalog, p *domain.StudentProfile, skills map[string]float64,
	text, userID string) (*VacancyAnalysis, error) {
	pv := ParseVacancy(cat, text)
	source := "rules"
	if lp, err := s.llmVacancy(ctx, cat, text, userID); err == nil {
		pv = mergeVacancy(pv, lp)
		source = "llm+rules"
	} else if !errors.Is(err, llm.ErrUnsupported) {
		s.log.Warn("llm vacancy parse failed, using rules", "err", err)
	}
	if len(pv.Requirements) == 0 {
		return nil, fmt.Errorf("%w: no catalog skills in vacancy text", domain.ErrValidation)
	}
	a := s.buildVacancyAnalysis(ctx, cat, p, skills, pv, text)
	a.Source = source
	return a, nil
}
