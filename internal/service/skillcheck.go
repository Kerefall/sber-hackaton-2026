package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
	"github.com/pulse/career-assistant/internal/metrics"
	"github.com/pulse/career-assistant/internal/skillcheck"
	"github.com/pulse/career-assistant/internal/storage"
)

// VerifiedSource — уровень навыка подтверждён мини-задачами. Самооценка из диалога и резюме
// такой уровень не перезаписывает.
const VerifiedSource = "verified"

const (
	skillCheckTTL       = 20 * time.Minute // время на одну попытку
	skillCheckPerDay    = 3                // попыток по одному навыку за сутки
	skillCheckMinutesUI = 10               // ориентир для студента
)

// SkillCheckInfo — навык, который можно подтвердить, и текущее состояние.
type SkillCheckInfo struct {
	Skill         string     `json:"skill"`
	Name          string     `json:"name"`
	Questions     int        `json:"questions"`
	Minutes       int        `json:"minutes"`
	CurrentLevel  float64    `json:"current_level"`
	CurrentSource string     `json:"current_source,omitempty"` // self | dialog | resume | course | verified …
	Verified      bool       `json:"verified"`
	LastLevel     *float64   `json:"last_level,omitempty"`
	LastCheckedAt *time.Time `json:"last_checked_at,omitempty"`
	AttemptsLeft  int        `json:"attempts_left"`
	OpenAttemptID string     `json:"open_attempt_id,omitempty"` // начатая и не отправленная попытка
	ForRoles      []string   `json:"for_roles,omitempty"`       // подходящие студенту роли, где навык нужен
	Reason        string     `json:"reason,omitempty"`
}

// SkillChecks — навыки, которые можно подтвердить. Сначала те, что уже есть в профиле
// без подтверждения и нужны подходящим ролям.
func (s *Service) SkillChecks(ctx context.Context, userID string) ([]SkillCheckInfo, error) {
	cat, p, skills, _, err := s.studentContext(ctx, userID)
	if err != nil {
		return nil, err
	}
	stats, err := s.store.SkillCheckStats(ctx, userID)
	if err != nil {
		return nil, err
	}
	return skillCheckList(cat, p, skills, stats), nil
}

func skillCheckList(cat *matching.Catalog, p *domain.StudentProfile, skills map[string]float64, stats map[string]storage.SkillCheckStat) []SkillCheckInfo {
	src := map[string]string{}
	for _, sk := range p.Skills {
		src[sk.Skill] = sk.Source
	}
	// навыки трёх самых подходящих ролей (не слабее 0.35, но хотя бы одной)
	forRoles := map[string][]string{}
	for i, m := range matching.RankRolesWith(cat, p, skills, nil) {
		if i >= 3 || (i > 0 && m.Score < 0.35) {
			break
		}
		if m.Role == nil {
			continue
		}
		for _, rs := range m.Role.Skills {
			forRoles[rs.Skill] = append(forRoles[rs.Skill], m.Title)
		}
	}
	var out []SkillCheckInfo
	for _, id := range skillcheck.Skills() {
		if _, ok := cat.Skills[id]; !ok {
			continue // навыка нет в справочнике платформы
		}
		st := stats[id]
		it := SkillCheckInfo{Skill: id, Name: cat.SkillName(id), Questions: skillcheck.Size(), Minutes: skillCheckMinutesUI,
			CurrentLevel: skills[id], CurrentSource: src[id], Verified: src[id] == VerifiedSource,
			LastLevel: st.LastLevel, LastCheckedAt: st.LastFinished, AttemptsLeft: max(0, skillCheckPerDay-st.AttemptsDay),
			OpenAttemptID: st.OpenID, ForRoles: forRoles[id]}
		switch {
		case it.Verified:
			it.Reason = "Уровень подтверждён. Можно пройти снова, если выросли."
		case it.CurrentLevel > 0 && len(it.ForRoles) > 0:
			it.Reason = "Уровень указан со слов — подтверди его: он нужен в ролях, которые тебе подходят."
		case it.CurrentLevel > 0:
			it.Reason = "Уровень указан со слов — подтверждённый ценнее в резюме и точнее в подборе."
		case len(it.ForRoles) > 0:
			it.Reason = "Нужен в подходящих тебе ролях — проверь, с какого уровня начинаешь."
		}
		out = append(out, it)
	}
	rank := func(it SkillCheckInfo) int {
		switch {
		case !it.Verified && it.CurrentLevel > 0 && len(it.ForRoles) > 0:
			return 0
		case !it.Verified && it.CurrentLevel > 0:
			return 1
		case !it.Verified && len(it.ForRoles) > 0:
			return 2
		case it.Verified:
			return 4
		}
		return 3
	}
	sort.SliceStable(out, func(a, b int) bool { return rank(out[a]) < rank(out[b]) })
	return out
}

// SkillCheckStart — начатая попытка: задачи без ответов.
type SkillCheckStart struct {
	AttemptID string                    `json:"attempt_id"`
	Skill     string                    `json:"skill"`
	Name      string                    `json:"name"`
	ExpiresAt time.Time                 `json:"expires_at"`
	Resumed   bool                      `json:"resumed"` // продолжение уже начатой попытки
	Rules     string                    `json:"rules"`
	Questions []skillcheck.QuestionView `json:"questions"`
}

func (s *Service) StartSkillCheck(ctx context.Context, userID, skill string) (*SkillCheckStart, error) {
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	if id, ok := cat.NormalizeSkill(skill); ok {
		skill = id
	}
	if !skillcheck.Has(skill) {
		return nil, fmt.Errorf("%w: для навыка «%s» пока нет задач; доступны: %s", domain.ErrValidation, skill, strings.Join(skillcheck.Skills(), ", "))
	}
	items := skillcheck.Pick(skill, rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64())))
	a, created, err := s.store.StartSkillCheck(ctx, userID, skill, items, skillCheckTTL, skillCheckPerDay)
	if err != nil {
		return nil, err
	}
	if !created {
		// продолжение: показываем те же задачи в том же порядке
		if err := json.Unmarshal(a.Items, &items); err != nil {
			return nil, err
		}
	}
	return &SkillCheckStart{AttemptID: a.ID, Skill: skill, Name: cat.SkillName(skill), ExpiresAt: a.ExpiresAt, Resumed: !created,
		Rules: fmt.Sprintf("%d задач: по две базового, уверенного и продвинутого уровня. Уровень засчитывается, если решены обе его задачи и все задачи уровней ниже. На попытку — %d минут, по одному навыку — %d попытки в сутки.",
			skillcheck.Size(), int(skillCheckTTL/time.Minute), skillCheckPerDay),
		Questions: skillcheck.View(items)}, nil
}

// SkillCheckResult — итог попытки.
type SkillCheckResult struct {
	AttemptID    string                  `json:"attempt_id"`
	Skill        string                  `json:"skill"`
	Name         string                  `json:"name"`
	Correct      int                     `json:"correct"`
	Total        int                     `json:"total"`
	Level        int                     `json:"level"`
	LevelLabel   string                  `json:"level_label"`
	Before       float64                 `json:"before"`
	BeforeSource string                  `json:"before_source,omitempty"`
	Tiers        []skillcheck.TierResult `json:"tiers"`
	Questions    []skillcheck.Graded     `json:"questions"`
	WeakTopics   []string                `json:"weak_topics"`
	Courses      []CourseHint            `json:"courses"` // что пройти, чтобы подтянуть
	Summary      string                  `json:"summary"`
	Changes      []string                `json:"changes"`
}

type CourseHint struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Level string `json:"level"`
	Hours int    `json:"hours"`
	URL   string `json:"url,omitempty"`
}

func (s *Service) SubmitSkillCheck(ctx context.Context, userID, attemptID string, answers map[string]string) (*SkillCheckResult, error) {
	if !isUUID(attemptID) {
		return nil, fmt.Errorf("%w: некорректный id попытки", domain.ErrValidation)
	}
	a, err := s.store.GetSkillCheck(ctx, attemptID)
	if err != nil {
		return nil, err
	}
	if a.UserID != userID {
		return nil, domain.ErrNotFound // чужие попытки не показываем
	}
	var items []skillcheck.Item
	if err := json.Unmarshal(a.Items, &items); err != nil {
		return nil, err
	}
	if answers == nil {
		answers = map[string]string{}
	}
	g := skillcheck.Grade(items, answers)
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	res := &SkillCheckResult{AttemptID: a.ID, Skill: a.Skill, Name: cat.SkillName(a.Skill), Correct: g.Correct, Total: g.Total,
		Level: g.Level, LevelLabel: levelLabel(float64(g.Level)), Tiers: g.Tiers, Questions: g.Questions, WeakTopics: g.WeakTopics,
		Courses: []CourseHint{}, Changes: []string{}}

	as, err := s.store.ListAssessments(ctx, userID)
	if err != nil {
		return nil, err
	}
	soft := hasSoftTest(as)
	answered := 0
	for _, q := range g.Questions {
		if q.Given != "" {
			answered++
		}
	}
	_, err = s.store.FinishSkillCheck(ctx, a.ID, userID, answers, g.Correct, g.Total, float64(g.Level), func(p *domain.StudentProfile) error {
		if answered == 0 {
			// попытку бросили, не ответив ни на одну задачу: уровень в профиле не трогаем
			return nil
		}
		res.Changes = applyVerified(p, a.Skill, float64(g.Level), res)
		ComputeCompleteness(p, soft)
		return nil
	})
	if err != nil {
		return nil, err
	}
	metrics.SkillChecks.Inc(a.Skill, fmt.Sprint(g.Level))
	if g.Level < skillcheck.MaxLevel {
		res.Courses = skillCourses(cat, a.Skill, g.Level, 2)
	}
	res.Summary = skillCheckSummary(res)
	if answered == 0 {
		res.Summary = "Ответов нет — уровень в профиле не изменился. Попробуй ещё раз, когда будет 10 свободных минут."
	}
	return res, nil
}

// applyVerified записывает подтверждённый уровень. Он заменяет уровень со слов (диалог, резюме,
// анкета) и предыдущую проверку — даже если оказался ниже: это честная отправная точка для плана.
func applyVerified(p *domain.StudentProfile, skill string, level float64, res *SkillCheckResult) []string {
	name := res.Name
	for i := range p.Skills {
		if p.Skills[i].Skill != skill {
			continue
		}
		res.Before, res.BeforeSource = p.Skills[i].Level, p.Skills[i].Source
		p.Skills[i].Level, p.Skills[i].Source = level, VerifiedSource
		switch {
		case level > res.Before:
			return []string{fmt.Sprintf("навык «%s»: подтверждён уровень %s (был %s)", name, lvl(level), lvl(res.Before))}
		case level < res.Before:
			return []string{fmt.Sprintf("навык «%s»: подтверждён уровень %s вместо %s", name, lvl(level), lvl(res.Before))}
		default:
			return []string{fmt.Sprintf("навык «%s»: уровень %s подтверждён", name, lvl(level))}
		}
	}
	if level <= 0 {
		return nil
	}
	p.Skills = append(p.Skills, domain.SkillLevel{Skill: skill, Level: level, Source: VerifiedSource})
	return []string{fmt.Sprintf("навык «%s» добавлен с подтверждённым уровнем %s", name, lvl(level))}
}

// skillCourses — курсы каталога, которые поднимают навык, подходящие по сложности.
func skillCourses(cat *matching.Catalog, skill string, level, n int) []CourseHint {
	type cand struct {
		c    domain.Course
		gain float64
		fit  int
	}
	want := "beginner"
	if level >= 2 {
		want = "intermediate"
	}
	if level >= 3 {
		want = "advanced"
	}
	var cs []cand
	for _, c := range cat.Courses {
		if !c.IsActive {
			continue
		}
		for _, sk := range c.Skills {
			if sk.Skill == skill {
				fit := 1
				if c.Level == want {
					fit = 0
				}
				cs = append(cs, cand{c, sk.Gain, fit})
			}
		}
	}
	sort.SliceStable(cs, func(a, b int) bool {
		if cs[a].fit != cs[b].fit {
			return cs[a].fit < cs[b].fit
		}
		return cs[a].gain > cs[b].gain
	})
	out := []CourseHint{}
	for _, c := range cs {
		if len(out) == n {
			break
		}
		out = append(out, CourseHint{ID: c.c.ID, Title: c.c.Title, Level: c.c.Level, Hours: c.c.DurationHours, URL: c.c.URL})
	}
	return out
}

func skillCheckSummary(r *SkillCheckResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: решено %d из %d. ", r.Name, r.Correct, r.Total)
	switch {
	case r.Level >= skillcheck.MaxLevel:
		b.WriteString("Подтверждён продвинутый уровень — отличный результат, в резюме он будет отмечен как подтверждённый.")
	case r.Level >= 2:
		fmt.Fprintf(&b, "Подтверждён уровень «%s».", r.LevelLabel)
	case r.Level == 1:
		b.WriteString("Базовые задачи пока решены не все — уровень засчитан как начальный.")
	default:
		b.WriteString("Пока не получилось — это нормально, теперь понятно, с чего начать.")
	}
	if r.BeforeSource != "" && r.BeforeSource != VerifiedSource && float64(r.Level) < r.Before {
		fmt.Fprintf(&b, " Раньше уровень был указан со слов (%s); подтверждённый точнее, и план будет честнее.", lvl(r.Before))
	}
	if len(r.WeakTopics) > 0 {
		fmt.Fprintf(&b, " Стоит подтянуть: %s.", strings.Join(r.WeakTopics, ", "))
	}
	if len(r.Courses) > 0 {
		fmt.Fprintf(&b, " Поможет курс «%s».", r.Courses[0].Title)
	}
	return b.String()
}

// ---------- в диалоге ----------

// skillCheckRequest распознаёт просьбу подтвердить навык: «проверь мой SQL», «хочу подтвердить навыки»,
// «дай задачи по Python». Возвращает навык ("" — навык не назван).
func skillCheckRequest(cat *matching.Catalog, text string) (string, bool) {
	t := strings.ToLower(strings.ReplaceAll(text, "ё", "е"))
	if isNegative(t) || containsAny(t, []string{"soft", "софт", "мягк"}) {
		return "", false
	}
	if !containsAny(t, []string{"подтверд", "проверь мой", "проверь мои", "проверь мою", "проверь свой", "проверить мой", "проверить свой",
		"проверить мои", "проверить уровень", "проверь уровень", "тест по ", "задачи по ", "задачу по ", "задачки", "экзамен по ",
		"как я знаю", "насколько я знаю", "насколько хорошо я знаю", "проверь мои знания", "проверь знания", "проверить знания"}) {
		return "", false
	}
	for _, id := range cat.FindSkillsInText(text) {
		if skillcheck.Has(id) {
			return id, true
		}
	}
	if containsAny(t, []string{"навык", "уровень", "скил", "знани"}) {
		return "", true
	}
	return "", false
}

// skillCheckOffers — что предложить в чате: названный навык или до трёх самых полезных.
func skillCheckOffers(list []SkillCheckInfo, skill string) []SkillCheckInfo {
	if skill != "" {
		for _, it := range list {
			if it.Skill == skill {
				return []SkillCheckInfo{it}
			}
		}
	}
	var out []SkillCheckInfo
	for _, it := range list {
		if len(out) == 3 {
			break
		}
		if !it.Verified {
			out = append(out, it)
		}
	}
	return out
}

func skillCheckOfferText(offers []SkillCheckInfo) string {
	if len(offers) == 0 {
		return "Задачи для подтверждения навыков пока есть для: " + strings.Join(skillcheck.Skills(), ", ") + "."
	}
	if len(offers) == 1 {
		o := offers[0]
		var b strings.Builder
		fmt.Fprintf(&b, "Давай проверим %s: %d коротких задач трёх уровней, около %d минут. ", o.Name, o.Questions, o.Minutes)
		if o.CurrentLevel > 0 && !o.Verified {
			fmt.Fprintf(&b, "Сейчас в профиле уровень %s со слов — после проверки он станет подтверждённым. ", lvl(o.CurrentLevel))
		}
		if o.AttemptsLeft == 0 {
			b.WriteString("На сегодня попытки по этому навыку закончились — загляни завтра.")
		} else {
			b.WriteString("Нажми «Начать проверку», когда будешь готов.")
		}
		return b.String()
	}
	names := make([]string, len(offers))
	for i, o := range offers {
		names[i] = o.Name
	}
	return "Подтвердить уровень можно короткими задачами — по 6 на навык, около 10 минут. Тебе в первую очередь пригодятся: " +
		strings.Join(names, ", ") + ". Выбери, с чего начать."
}

func skillCheckBlock(offers []SkillCheckInfo) string {
	if len(offers) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n## Подтверждение навыков\nСтудент просит проверить навык. Интерфейс покажет кнопку запуска проверки (6 задач, ~10 минут). ")
	b.WriteString("Коротко и по-доброму предложи пройти её, не задавай задачи сам и не оценивай уровень за студента. Варианты: ")
	for i, o := range offers {
		if i > 0 {
			b.WriteString("; ")
		}
		fmt.Fprintf(&b, "%s (сейчас %s", o.Name, lvl(o.CurrentLevel))
		if o.Verified {
			b.WriteString(", подтверждён")
		}
		b.WriteString(")")
	}
	b.WriteString(".")
	return b.String()
}
