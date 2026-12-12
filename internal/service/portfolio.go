package service

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/llm"
	"github.com/pulse/career-assistant/internal/matching"
	"github.com/pulse/career-assistant/internal/skillcheck"
)

// ---------- Портфолио ----------

var portfolioKinds = map[string]bool{"project": true, "course": true, "event": true, "experience": true, "achievement": true}

type PortfolioInput struct {
	Kind        *string   `json:"kind"`
	Title       *string   `json:"title"`
	Description *string   `json:"description"`
	URL         *string   `json:"url"`
	Skills      *[]string `json:"skills"`
	OccurredAt  *string   `json:"occurred_at"` // YYYY-MM-DD или RFC3339
	Hidden      *bool     `json:"hidden"`
}

func (s *Service) Portfolio(ctx context.Context, userID string) ([]domain.PortfolioItem, error) {
	return s.store.ListPortfolio(ctx, userID)
}

func (s *Service) AddPortfolioItem(ctx context.Context, userID string, in PortfolioInput) (*domain.PortfolioItem, error) {
	it := &domain.PortfolioItem{UserID: userID, Kind: "project", Source: "manual", OccurredAt: time.Now()}
	if err := s.applyPortfolioInput(ctx, it, in); err != nil {
		return nil, err
	}
	if it.Title == "" {
		return nil, fmt.Errorf("%w: нужен title", domain.ErrValidation)
	}
	if _, err := s.store.AddPortfolioItem(ctx, it); err != nil {
		return nil, err
	}
	return it, nil
}

func (s *Service) UpdatePortfolioItem(ctx context.Context, userID, id string, in PortfolioInput) (*domain.PortfolioItem, error) {
	it, err := s.ownPortfolioItem(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	if err := s.applyPortfolioInput(ctx, it, in); err != nil {
		return nil, err
	}
	if it.Title == "" {
		return nil, fmt.Errorf("%w: title не может быть пустым", domain.ErrValidation)
	}
	if err := s.store.UpdatePortfolioItem(ctx, it); err != nil {
		return nil, err
	}
	return it, nil
}

func (s *Service) DeletePortfolioItem(ctx context.Context, userID, id string) error {
	if _, err := s.ownPortfolioItem(ctx, userID, id); err != nil {
		return err
	}
	return s.store.DeletePortfolioItem(ctx, id)
}

func (s *Service) ownPortfolioItem(ctx context.Context, userID, id string) (*domain.PortfolioItem, error) {
	it, err := s.store.GetPortfolioItem(ctx, id)
	if err != nil {
		return nil, err
	}
	if it.UserID != userID {
		return nil, domain.ErrNotFound // чужие записи не раскрываем даже фактом существования
	}
	return it, nil
}

func (s *Service) applyPortfolioInput(ctx context.Context, it *domain.PortfolioItem, in PortfolioInput) error {
	if in.Kind != nil {
		if !portfolioKinds[*in.Kind] {
			return fmt.Errorf("%w: kind: project|course|event|experience|achievement", domain.ErrValidation)
		}
		it.Kind = *in.Kind
	}
	if in.Title != nil {
		it.Title = strings.TrimSpace(*in.Title)
		if utf8.RuneCountInString(it.Title) > 200 {
			return fmt.Errorf("%w: title до 200 символов", domain.ErrValidation)
		}
	}
	if in.Description != nil {
		it.Description = strings.TrimSpace(*in.Description)
		if utf8.RuneCountInString(it.Description) > 3000 {
			return fmt.Errorf("%w: description до 3000 символов", domain.ErrValidation)
		}
	}
	if in.URL != nil {
		u := strings.TrimSpace(*in.URL)
		if u != "" {
			pu, err := url.Parse(u)
			if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
				return fmt.Errorf("%w: url должен начинаться с http:// или https://", domain.ErrValidation)
			}
		}
		it.URL = u
	}
	if in.Skills != nil {
		cat, err := s.Catalog(ctx)
		if err != nil {
			return err
		}
		var ids []string
		for _, sk := range *in.Skills {
			if id, ok := cat.NormalizeSkill(sk); ok && !contains(ids, id) {
				ids = append(ids, id)
			}
		}
		it.Skills = ids
	}
	if in.OccurredAt != nil && *in.OccurredAt != "" {
		t, err := parseTime(*in.OccurredAt)
		if err != nil {
			if t, err = time.Parse("2006-01-02", *in.OccurredAt); err != nil {
				return fmt.Errorf("%w: occurred_at: YYYY-MM-DD", domain.ErrValidation)
			}
		}
		it.OccurredAt = t
	}
	if in.Hidden != nil {
		it.Hidden = *in.Hidden
	}
	return nil
}

// addAutoPortfolio — запись из траектории (курс, мероприятие, проект). Ошибки не прерывают
// основное действие: портфолио — побочный результат.
func (s *Service) addAutoPortfolio(ctx context.Context, it domain.PortfolioItem) {
	it.Source = "trajectory"
	if it.OccurredAt.IsZero() {
		it.OccurredAt = time.Now()
	}
	if _, err := s.store.AddPortfolioItem(ctx, &it); err != nil {
		s.log.Warn("auto portfolio item", "err", err, "ref", it.RefKind+":"+it.RefID)
	}
}

func courseItem(userID string, c *domain.Course) domain.PortfolioItem {
	var skills []string
	for _, cs := range c.Skills {
		skills = append(skills, cs.Skill)
	}
	desc := fmt.Sprintf("%d ч", c.DurationHours)
	if c.Provider != "" {
		desc = c.Provider + ", " + desc
	}
	return domain.PortfolioItem{UserID: userID, Kind: "course", Title: c.Title, Description: desc, URL: c.URL, Skills: skills, RefKind: "course", RefID: c.ID}
}

func eventItem(userID string, e *domain.Event) domain.PortfolioItem {
	desc := e.ExpertName
	if e.ExpertPosition != "" {
		desc += " (" + e.ExpertPosition + ")"
	}
	return domain.PortfolioItem{UserID: userID, Kind: "event", Title: e.Title, Description: strings.TrimSpace(desc), Skills: e.Skills,
		RefKind: "event", RefID: e.ID, OccurredAt: e.StartsAt}
}

// ---------- Резюме ----------

type ResumeSkill struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Level    float64 `json:"level"`
	Label    string  `json:"label"`
	ForRole  bool    `json:"for_role"` // требуется целевой роли
	Verified bool    `json:"verified"` // уровень подтверждён задачами
}

type ResumeEntry struct {
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	URL         string   `json:"url,omitempty"`
	Date        string   `json:"date,omitempty"` // ММ.ГГГГ
	Skills      []string `json:"skills,omitempty"`
}

type Resume struct {
	Name       string        `json:"name"`
	Email      string        `json:"email"`
	City       string        `json:"city,omitempty"`
	Headline   string        `json:"headline"`
	TargetRole *RoleRank     `json:"target_role,omitempty"`
	Education  string        `json:"education,omitempty"`
	Summary    string        `json:"summary"`
	HardSkills []ResumeSkill `json:"hard_skills"`
	SoftSkills []ResumeSkill `json:"soft_skills"`
	Projects   []ResumeEntry `json:"projects"`
	Experience []ResumeEntry `json:"experience"`
	Courses    []ResumeEntry `json:"courses"`
	Events     []ResumeEntry `json:"events"`
	Tips       []string      `json:"tips"`
	Source     string        `json:"source"` // rules | llm
	Markdown   string        `json:"markdown"`
}

// BuildResume собирает резюме под целевую роль из профиля, результатов тестов и портфолио.
// Роль: явно переданная, иначе роль принятой траектории, иначе лучшая по подбору.
func (s *Service) BuildResume(ctx context.Context, userID, roleID string) (*Resume, error) {
	u, err := s.store.UserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	cat, p, skills, _, err := s.studentContext(ctx, userID)
	if err != nil {
		return nil, err
	}
	items, err := s.store.ListPortfolio(ctx, userID)
	if err != nil {
		return nil, err
	}
	if roleID != "" && cat.Role(roleID) == nil {
		return nil, fmt.Errorf("%w: неизвестная роль %q", domain.ErrValidation, roleID)
	}
	if roleID == "" {
		if act, err := s.store.ListTrajectories(ctx, userID, "active"); err == nil && len(act) > 0 {
			roleID = act[0].RoleID
		}
	}
	ranked := matching.RankRolesWith(cat, p, skills, nil)
	var target *matching.RoleMatch
	for i := range ranked {
		if (roleID == "" && i == 0) || ranked[i].RoleID == roleID {
			target = &ranked[i]
			break
		}
	}
	r := buildResume(cat, u, p, skills, items, target)
	r.Source = "rules"
	if summary, ok := s.llmResumeSummary(ctx, userID, r); ok {
		r.Summary, r.Source = summary, "llm"
	}
	r.Markdown = ResumeMarkdown(r)
	return r, nil
}

// levelLabel — словесный уровень навыка: 1 начальный, 2 базовый, 3 уверенный, 4 продвинутый, 5 эксперт
// (совпадает с уровнями сложности задач подтверждения навыков).
func levelLabel(l float64) string {
	switch {
	case l >= 4.5:
		return "эксперт"
	case l >= 3.5:
		return "продвинутый"
	case l >= 2.5:
		return "уверенный"
	case l >= 1.5:
		return "базовый"
	case l >= 0.5:
		return "начальный"
	default:
		return "не подтверждён"
	}
}

func buildResume(cat *matching.Catalog, u *domain.User, p *domain.StudentProfile, skills map[string]float64,
	items []domain.PortfolioItem, target *matching.RoleMatch) *Resume {
	r := &Resume{Name: u.FullName, Email: u.Email, City: p.City, HardSkills: []ResumeSkill{}, SoftSkills: []ResumeSkill{},
		Projects: []ResumeEntry{}, Experience: []ResumeEntry{}, Courses: []ResumeEntry{}, Events: []ResumeEntry{}, Tips: []string{}}
	need := map[string]float64{}
	if target != nil {
		r.TargetRole = &RoleRank{RoleID: target.RoleID, Title: target.Title, Score: target.Score}
		r.Headline = "Стажёр / junior — " + target.Title
		if role := cat.Role(target.RoleID); role != nil {
			for _, rs := range role.Skills {
				need[rs.Skill] = rs.Weight
			}
			r.Headline = "Стажёр / junior — " + role.Title
		}
	} else {
		r.Headline = "Студент в поиске стажировки"
	}

	var edu []string
	for _, x := range []string{p.University, p.Faculty, p.Specialty} {
		if x != "" {
			edu = append(edu, x)
		}
	}
	r.Education = strings.Join(edu, ", ")
	if p.CourseYear > 0 {
		r.Education = strings.TrimPrefix(r.Education+fmt.Sprintf(", %d курс", p.CourseYear), ", ")
	}

	// навыки: сначала нужные целевой роли, затем по уровню
	verified := map[string]bool{}
	for _, sk := range p.Skills {
		verified[sk.Skill] = sk.Source == VerifiedSource
	}
	for id, lvl := range skills {
		if lvl < 1 {
			continue
		}
		sk, ok := cat.Skills[id]
		if !ok {
			continue
		}
		rs := ResumeSkill{ID: id, Name: sk.Name, Level: lvl, Label: levelLabel(lvl), ForRole: need[id] > 0, Verified: verified[id]}
		if sk.Category == domain.SkillSoft {
			r.SoftSkills = append(r.SoftSkills, rs)
		} else {
			r.HardSkills = append(r.HardSkills, rs)
		}
	}
	order := func(list []ResumeSkill) {
		sort.Slice(list, func(a, b int) bool {
			if list[a].ForRole != list[b].ForRole {
				return list[a].ForRole
			}
			if list[a].Level != list[b].Level {
				return list[a].Level > list[b].Level
			}
			return list[a].Name < list[b].Name
		})
	}
	order(r.HardSkills)
	order(r.SoftSkills)
	if len(r.SoftSkills) > 6 {
		r.SoftSkills = r.SoftSkills[:6]
	}

	names := func(ids []string) []string {
		var out []string
		for _, id := range ids {
			out = append(out, cat.SkillName(id))
		}
		return out
	}
	for _, it := range items {
		if it.Hidden {
			continue
		}
		e := ResumeEntry{Title: it.Title, Description: it.Description, URL: it.URL, Date: it.OccurredAt.Format("01.2006"), Skills: names(it.Skills)}
		switch it.Kind {
		case "project", "achievement":
			r.Projects = append(r.Projects, e)
		case "experience":
			r.Experience = append(r.Experience, e)
		case "course":
			r.Courses = append(r.Courses, e)
		case "event":
			r.Events = append(r.Events, e)
		}
	}
	for _, x := range p.Experience {
		if strings.TrimSpace(x) != "" && !hasEntry(r.Experience, x) {
			r.Experience = append(r.Experience, ResumeEntry{Title: x})
		}
	}
	r.Summary = resumeSummary(p, r)
	r.Tips = resumeTips(cat, p, r, target)
	return r
}

func hasEntry(list []ResumeEntry, title string) bool {
	for _, e := range list {
		if strings.EqualFold(e.Title, title) {
			return true
		}
	}
	return false
}

func resumeSummary(p *domain.StudentProfile, r *Resume) string {
	var parts []string
	// без «студент/студентка»: пол из профиля не известен, формулировка нейтральная
	who := "Учусь в вузе"
	if p.CourseYear > 0 {
		who = fmt.Sprintf("Учусь на %d курсе", p.CourseYear)
	}
	if p.Specialty != "" {
		who += " (" + p.Specialty + ")"
	} else if p.Faculty != "" {
		who += " (" + p.Faculty + ")"
	}
	if r.TargetRole != nil {
		parts = append(parts, fmt.Sprintf("%s, ищу стажировку или junior-позицию по направлению «%s».", who, r.TargetRole.Title))
	} else {
		parts = append(parts, who+", ищу первую стажировку.")
	}
	var strong []string
	for _, s := range r.HardSkills {
		if len(strong) == 3 {
			break
		}
		if s.Level >= 2 {
			strong = append(strong, s.Name)
		}
	}
	if len(strong) > 0 {
		parts = append(parts, "Сильные стороны: "+strings.Join(strong, ", ")+".")
	}
	var proof []string
	if n := len(r.Projects); n > 0 {
		proof = append(proof, fmt.Sprintf("%d %s", n, plural(n, "проект", "проекта", "проектов")))
	}
	if n := len(r.Courses); n > 0 {
		proof = append(proof, fmt.Sprintf("%d %s", n, plural(n, "пройденный курс", "пройденных курса", "пройденных курсов")))
	}
	if len(proof) > 0 {
		parts = append(parts, "В портфолио: "+strings.Join(proof, " и ")+".")
	}
	return strings.Join(parts, " ")
}

func resumeTips(cat *matching.Catalog, p *domain.StudentProfile, r *Resume, target *matching.RoleMatch) []string {
	tips := []string{}
	if len(r.Projects) == 0 {
		tips = append(tips, "Добавь хотя бы один проект — для стажировки это главный аргумент. Подойдёт учебный или пет-проект со ссылкой на результат.")
	} else {
		for _, pr := range r.Projects {
			if pr.URL == "" {
				tips = append(tips, fmt.Sprintf("У проекта «%s» нет ссылки — добавь GitHub, Behance или документ с результатом.", pr.Title))
				break
			}
		}
	}
	if target != nil && len(target.Gaps) > 0 {
		var g []string
		for i, gap := range target.Gaps {
			if i == 3 {
				break
			}
			g = append(g, cat.SkillName(gap.Skill))
		}
		tips = append(tips, "Чтобы резюме сильнее совпадало с ролью, подтяни: "+strings.Join(g, ", ")+". Курсы есть в твоей траектории.")
	}
	for _, s := range r.HardSkills {
		if s.ForRole && !s.Verified && skillcheck.Has(s.ID) {
			tips = append(tips, fmt.Sprintf("Подтверди «%s» короткими задачами (около 10 минут) — в резюме навык будет отмечен как подтверждённый.", s.Name))
			break
		}
	}
	if len(r.SoftSkills) == 0 {
		tips = append(tips, "Пройди мини-тест soft skills в диалоге — результаты попадут в резюме.")
	}
	if p.University == "" || p.CourseYear == 0 {
		tips = append(tips, "Заполни вуз и курс в профиле — работодатели ищут стажёров по этим полям.")
	}
	return tips
}

// ResumeMarkdown — резюме в Markdown для скачивания и вставки в hh.ru.
func ResumeMarkdown(r *Resume) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n**%s**\n\n", r.Name, r.Headline)
	var contacts []string
	for _, x := range []string{r.Email, r.City} {
		if x != "" {
			contacts = append(contacts, x)
		}
	}
	if len(contacts) > 0 {
		b.WriteString(strings.Join(contacts, " · ") + "\n\n")
	}
	fmt.Fprintf(&b, "## О себе\n\n%s\n\n", r.Summary)
	if r.Education != "" {
		fmt.Fprintf(&b, "## Образование\n\n%s\n\n", r.Education)
	}
	if len(r.HardSkills) > 0 || len(r.SoftSkills) > 0 {
		b.WriteString("## Навыки\n\n")
		for _, s := range r.HardSkills {
			mark := ""
			if s.Verified {
				mark = " (подтверждено задачами на платформе «Пульс»)"
			}
			fmt.Fprintf(&b, "- %s — %s%s\n", s.Name, s.Label, mark)
		}
		if len(r.SoftSkills) > 0 {
			var soft []string
			for _, s := range r.SoftSkills {
				soft = append(soft, s.Name)
			}
			fmt.Fprintf(&b, "- Гибкие навыки: %s\n", strings.Join(soft, ", "))
		}
		b.WriteString("\n")
	}
	section := func(title string, list []ResumeEntry) {
		if len(list) == 0 {
			return
		}
		fmt.Fprintf(&b, "## %s\n\n", title)
		for _, e := range list {
			line := "- **" + e.Title + "**"
			if e.Date != "" && e.Date != "01.0001" {
				line += " (" + e.Date + ")"
			}
			if e.Description != "" {
				line += " — " + e.Description
			}
			if e.URL != "" {
				line += " · " + e.URL
			}
			b.WriteString(line + "\n")
			if len(e.Skills) > 0 {
				fmt.Fprintf(&b, "  Навыки: %s\n", strings.Join(e.Skills, ", "))
			}
		}
		b.WriteString("\n")
	}
	section("Проекты", r.Projects)
	section("Опыт", r.Experience)
	section("Курсы", r.Courses)
	section("Профессиональные мероприятия", r.Events)
	return strings.TrimSpace(b.String()) + "\n"
}

const promptResume = `Ты помогаешь студенту написать раздел «О себе» для резюме на стажировку.
Пиши от первого лица, 2–3 предложения, деловым живым языком, без штампов («коммуникабельный, стрессоустойчивый»).
Опирайся ТОЛЬКО на факты из данных ниже: не придумывай опыт, компании, цифры и навыки, которых нет.
Ответ — только текст раздела, без заголовка и кавычек.`

func (s *Service) llmResumeSummary(ctx context.Context, userID string, r *Resume) (string, bool) {
	var facts strings.Builder
	fmt.Fprintf(&facts, "Целевая роль: %s\nОбразование: %s\n", r.Headline, r.Education)
	for _, sk := range r.HardSkills {
		v := ""
		if sk.Verified {
			v = ", подтверждён задачами"
		}
		fmt.Fprintf(&facts, "Навык: %s (%s%s)\n", sk.Name, sk.Label, v)
	}
	for _, e := range append(append([]ResumeEntry{}, r.Projects...), r.Experience...) {
		fmt.Fprintf(&facts, "Проект/опыт: %s. %s\n", e.Title, e.Description)
	}
	for _, e := range r.Courses {
		fmt.Fprintf(&facts, "Курс: %s\n", e.Title)
	}
	fmt.Fprintf(&facts, "Черновик: %s", r.Summary)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, _, err := s.llm.Complete(ctx, llm.Request{
		SystemStatic: promptResume, Messages: []llm.Message{{Role: "user", Content: facts.String()}},
		MaxTokens: 400, Purpose: "resume", Effort: "low", UserID: userID, Fallback: r.Summary,
	})
	out = strings.TrimSpace(out)
	if err != nil || out == "" || out == r.Summary || utf8.RuneCountInString(out) > 800 {
		return "", false
	}
	return out, true
}
