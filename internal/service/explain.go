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

// Explanation — «почему мне это предложили»: понятные доводы за и против по профилю студента.
// Считается движком подбора, без LLM, теми же правилами, по которым элемент попал в план.
type Explanation struct {
	Kind    string            `json:"kind"`
	ID      string            `json:"id"`
	Title   string            `json:"title"`
	Fit     string            `json:"fit"` // high | medium | low
	Summary string            `json:"summary"`
	Reasons []Reason          `json:"reasons"`
	ForRole *RoleRef          `json:"for_role,omitempty"` // ради какой из ваших ролей
	Step    *StepContext      `json:"step,omitempty"`
	Gaps    []domain.SkillGap `json:"gaps,omitempty"`
}

// Reason — один довод: plus (за), minus (против) или info (к сведению).
type Reason struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type RoleRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// StepContext — место шага в траектории.
type StepContext struct {
	TrajectoryID    string `json:"trajectory_id"`
	TrajectoryTitle string `json:"trajectory_title"`
	Order           int    `json:"order"`
	Weeks           string `json:"weeks"`
}

type explainer struct {
	cat     *matching.Catalog
	p       *domain.StudentProfile
	skills  map[string]float64
	ranked  []matching.RoleMatch
	hasSoft bool
	focus   string // роль траектории, если объясняется её шаг
	now     time.Time
}

func (x *explainer) add(e *Explanation, typ, format string, args ...any) {
	e.Reasons = append(e.Reasons, Reason{Type: typ, Text: fmt.Sprintf(format, args...)})
}

// topRoles — до трёх лучших ролей студента без отвергнутых им.
func (x *explainer) topRoles() []matching.RoleMatch {
	var out []matching.RoleMatch
	if m, _ := x.match(x.focus); m != nil {
		out = append(out, *m)
	}
	for _, m := range x.ranked {
		if m.RoleID == x.focus || matching.PersonalSign(x.p.Ratings, "role", m.RoleID) < 0 {
			continue
		}
		out = append(out, m)
		if len(out) == 3 {
			break
		}
	}
	return out
}

func (x *explainer) match(roleID string) (*matching.RoleMatch, int) {
	for i := range x.ranked {
		if x.ranked[i].RoleID == roleID {
			return &x.ranked[i], i + 1
		}
	}
	return nil, 0
}

func fitOf(score float64) string {
	switch {
	case score >= 0.65:
		return "high"
	case score >= 0.45:
		return "medium"
	}
	return "low"
}

var fitWords = map[string]string{"high": "хорошо подходит", "medium": "подходит частично", "low": "подходит слабо"}

// Explain объясняет роль, курс, мероприятие, вакансию или шаг траектории.
func (s *Service) Explain(ctx context.Context, userID, kind, id string) (*Explanation, error) {
	cat, p, skills, as, err := s.studentContext(ctx, userID)
	if err != nil {
		return nil, err
	}
	x := &explainer{cat: cat, p: p, skills: skills, hasSoft: hasSoftTest(as), now: time.Now()}
	x.ranked = matching.RankRolesWith(cat, p, skills, s.roleAffinity(ctx, cat, p, ""))

	var step *StepContext
	if kind == "step" {
		if !isUUID(id) {
			return nil, domain.ErrNotFound
		}
		st, owner, err := s.store.GetStep(ctx, id)
		if err != nil || owner != userID {
			return nil, domain.ErrNotFound
		}
		t, err := s.store.GetTrajectory(ctx, st.TrajectoryID)
		if err != nil {
			return nil, err
		}
		x.focus = t.RoleID
		step = &StepContext{TrajectoryID: t.ID, TrajectoryTitle: t.Title, Order: st.Order, Weeks: weeksText(st.WeekFrom, st.WeekTo)}
		switch st.Kind {
		case domain.StepCourse, domain.StepEvent, domain.StepVacancy:
			kind, id = string(st.Kind), st.RefID
		default:
			e := &Explanation{Kind: "step", ID: st.ID, Title: st.Title, Fit: "medium", Step: step, Reasons: []Reason{}}
			x.add(e, "info", "Практический шаг траектории «%s»: %s", t.Title, firstSentence(st.Description))
			if len(st.Skills) > 0 {
				x.add(e, "plus", "Тренирует %s — это нужно для выбранной роли.", x.skillList(st.Skills))
			}
			x.add(e, "info", "Когда в плане: %s — после теории практика закрепляет навыки.", step.Weeks)
			e.Summary = "Практика закрепляет навыки, которые вы получаете на курсах плана."
			return e, nil
		}
	}

	var e *Explanation
	switch kind {
	case "role":
		e, err = x.role(id)
	case "course":
		e, err = x.course(id)
	case "event":
		e, err = x.event(id)
	case "vacancy":
		e, err = x.vacancy(id)
	default:
		return nil, fmt.Errorf("%w: kind — role, course, event, vacancy или step", domain.ErrValidation)
	}
	if err != nil {
		return nil, err
	}
	if step != nil {
		e.Step = step
		e.Reasons = append([]Reason{{Type: "info", Text: fmt.Sprintf("Шаг %d траектории «%s», %s.", step.Order, step.TrajectoryTitle, step.Weeks)}}, e.Reasons...)
	}
	return e, nil
}

func (x *explainer) role(id string) (*Explanation, error) {
	r := x.cat.Role(id)
	if r == nil {
		return nil, fmt.Errorf("%w: роль не найдена", domain.ErrNotFound)
	}
	e := &Explanation{Kind: "role", ID: r.ID, Title: r.Title, Reasons: []Reason{}}
	m, pos := x.match(r.ID)
	if m == nil {
		return nil, fmt.Errorf("%w: роль не найдена", domain.ErrNotFound)
	}
	e.Fit = fitOf(m.Score)
	e.Gaps = m.Gaps
	bd := m.Breakdown
	if len(m.Strengths) > 0 {
		x.add(e, "plus", "Уже есть нужные навыки: %s.", strings.Join(limitStr(m.Strengths, 4), ", "))
	}
	if len(m.Gaps) > 0 {
		var parts []string
		for _, g := range m.Gaps[:min(3, len(m.Gaps))] {
			parts = append(parts, fmt.Sprintf("%s (сейчас %s, нужно %s)", g.Name, lvl(g.Current), lvl(g.Required)))
		}
		x.add(e, "minus", "Не хватает: %s.", strings.Join(parts, ", "))
	} else {
		x.add(e, "plus", "Все ключевые навыки роли уже на нужном уровне.")
	}
	if in := m.Matched["interests"]; len(in) > 0 {
		x.add(e, "plus", "Совпадает с вашими интересами: %s.", strings.Join(limitStr(in, 4), ", "))
	} else if bd["interests"] < 0.2 && len(x.p.Interests) > 0 {
		x.add(e, "minus", "С вашими интересами пересекается мало.")
	}
	if vs := m.Matched["values"]; len(vs) > 0 {
		x.add(e, "plus", "Даёт то, что для вас важно: %s.", strings.Join(limitStr(vs, 3), ", "))
	}
	switch {
	case !x.hasSoft:
		x.add(e, "info", "Мягкие навыки пока не учтены — пройдите мини-тест, и подбор станет точнее.")
	case bd["soft_skills"] >= 0.7:
		x.add(e, "plus", "Мягкие навыки по тесту подходят роли.")
	case bd["soft_skills"] < 0.4:
		x.add(e, "minus", "Мягкие навыки, которые ценит роль, по тесту пока слабее.")
	}
	if bd["liked_in_dialog"] > 0 {
		x.add(e, "plus", "В разговоре вы говорили, что роль вам интересна.")
	}
	if bd["disliked_in_dialog"] < 0 {
		x.add(e, "minus", "В разговоре вы говорили, что роль вам не нравится.")
	}
	switch matching.PersonalSign(x.p.Ratings, "role", r.ID) {
	case 1:
		x.add(e, "plus", "Вы отметили роль как понравившуюся — она поднята в рейтинге.")
	case -1:
		x.add(e, "minus", "Вы отметили, что роль не нравится, — в траектории и сравнения она не попадает.")
	}
	if bd["semantic"] >= 0.5 {
		x.add(e, "plus", "Ваш рассказ о себе по смыслу близок к описанию роли.")
	}
	e.Summary = fmt.Sprintf("Роль %s: %d-е место из %d в вашем рейтинге, совпадение %.0f%%.", fitWords[e.Fit], pos, len(x.ranked), m.Score*100)
	return e, nil
}

// roleGaps — разрывы по навыку в ваших лучших ролях.
func (x *explainer) gapsBySkill() (map[string][]roleGap, []matching.RoleMatch) {
	top := x.topRoles()
	out := map[string][]roleGap{}
	for _, m := range top {
		for _, g := range m.Gaps {
			out[g.Skill] = append(out[g.Skill], roleGap{role: m, gap: g})
		}
	}
	return out, top
}

type roleGap struct {
	role matching.RoleMatch
	gap  domain.SkillGap
}

func (x *explainer) course(id string) (*Explanation, error) {
	c := x.cat.Course(id)
	if c == nil {
		return nil, fmt.Errorf("%w: курс не найден", domain.ErrNotFound)
	}
	e := &Explanation{Kind: "course", ID: c.ID, Title: c.Title, Reasons: []Reason{}}
	gaps, top := x.gapsBySkill()
	closes := 0
	var role *matching.RoleMatch
	for _, cs := range c.Skills {
		rg := gaps[cs.Skill]
		if len(rg) == 0 {
			continue
		}
		closes++
		g := rg[0]
		if role == nil {
			r := g.role
			role = &r
		}
		x.add(e, "plus", "Закрывает разрыв по навыку «%s» для роли «%s»: сейчас %s, нужно %s.",
			g.gap.Name, g.role.Title, lvl(g.gap.Current), lvl(g.gap.Required))
	}
	if closes == 0 {
		var have []string
		for _, cs := range c.Skills {
			have = append(have, x.cat.SkillName(cs.Skill))
		}
		if len(top) > 0 {
			x.add(e, "minus", "Не закрывает разрывов для ваших ближайших ролей (%s): навыки курса — %s.", roleTitles(top), strings.Join(limitStr(have, 4), ", "))
		}
	}
	if role != nil {
		e.ForRole = &RoleRef{ID: role.RoleID, Title: role.Title}
	}
	x.formatReason(e, c.Format, "Курс")
	if c.DurationHours > 0 {
		if wh := x.p.WeeklyHours; wh > 0 {
			weeks := int(math.Ceil(float64(c.DurationHours) / float64(wh)))
			x.add(e, "info", "%d ч — около %d %s при ваших %d ч в неделю.", c.DurationHours, weeks, plural(weeks, "недели", "недель", "недель"), wh)
		} else {
			x.add(e, "info", "Длительность — %d ч.", c.DurationHours)
		}
	}
	if c.Price == 0 {
		x.add(e, "plus", "Бесплатный.")
	}
	x.crowdReason(e, "course", c.ID, "курс")
	switch matching.PersonalSign(x.p.Ratings, "course", c.ID) {
	case 1:
		x.add(e, "plus", "Вы отметили курс как понравившийся — он предлагается в первую очередь.")
	case -1:
		x.add(e, "minus", "Вы отметили, что курс не нравится, — в новые планы он не попадёт.")
	}
	e.Fit = fitByReasons(e, closes > 0)
	switch {
	case closes > 0 && role != nil:
		e.Summary = fmt.Sprintf("Курс закрывает %d %s для роли «%s».", closes, plural(closes, "разрыв", "разрыва", "разрывов"), role.Title)
	default:
		e.Summary = "Курс напрямую не закрывает разрывов для ваших ближайших ролей."
	}
	return e, nil
}

func (x *explainer) event(id string) (*Explanation, error) {
	ev := x.cat.Event(id)
	if ev == nil {
		return nil, fmt.Errorf("%w: мероприятие не найдено", domain.ErrNotFound)
	}
	e := &Explanation{Kind: "event", ID: ev.ID, Title: ev.Title, Reasons: []Reason{}}
	gaps, top := x.gapsBySkill()
	strong := false
	for _, m := range top {
		for _, rid := range ev.RoleIDs {
			if rid == m.RoleID {
				strong = true
				if e.ForRole == nil {
					e.ForRole = &RoleRef{ID: m.RoleID, Title: m.Title}
				}
				x.add(e, "plus", "Встреча для роли «%s», которая вам подходит: можно расспросить практика.", m.Title)
			}
		}
	}
	var topics []string
	for _, sk := range ev.Skills {
		if len(gaps[sk]) > 0 {
			topics = append(topics, x.cat.SkillName(sk))
		}
	}
	if len(topics) > 0 {
		strong = true
		x.add(e, "plus", "Темы, которых вам не хватает: %s.", strings.Join(limitStr(topics, 3), ", "))
	}
	if !strong {
		x.add(e, "minus", "Не связано с вашими ближайшими ролями (%s).", roleTitles(top))
	}
	if ev.ExpertName != "" {
		who := ev.ExpertName
		if ev.ExpertPosition != "" {
			who += ", " + ev.ExpertPosition
		}
		x.add(e, "info", "Эксперт — %s.", who)
	}
	if ev.StartsAt.Before(x.now) {
		x.add(e, "minus", "Мероприятие уже прошло.")
	} else {
		x.add(e, "info", "Когда: %s.", fmtWhen(ev.StartsAt))
	}
	x.formatReason(e, ev.Format, "Мероприятие")
	x.crowdReason(e, "event", ev.ID, "мероприятие")
	if matching.PersonalSign(x.p.Ratings, "event", ev.ID) < 0 {
		x.add(e, "minus", "Вы отметили, что мероприятие не нравится.")
	}
	e.Fit = fitByReasons(e, strong)
	if e.ForRole != nil {
		e.Summary = fmt.Sprintf("Живая встреча по роли «%s» — шанс узнать профессию изнутри.", e.ForRole.Title)
	} else if strong {
		e.Summary = "Мероприятие по навыкам, которых вам не хватает."
	} else {
		e.Summary = "Мероприятие не связано с вашими ближайшими ролями."
	}
	return e, nil
}

func (x *explainer) vacancy(id string) (*Explanation, error) {
	v := x.cat.Vacancy(id)
	if v == nil {
		return nil, fmt.Errorf("%w: вакансия не найдена", domain.ErrNotFound)
	}
	e := &Explanation{Kind: "vacancy", ID: v.ID, Title: v.Title, Reasons: []Reason{}}
	m, pos := x.match(v.RoleID)
	if m != nil {
		e.ForRole = &RoleRef{ID: m.RoleID, Title: m.Title}
		x.add(e, map[bool]string{true: "plus", false: "minus"}[m.Score >= 0.45],
			"Роль «%s» вам %s (%d-е место из %d).", m.Title, fitWords[fitOf(m.Score)], pos, len(x.ranked))
	}
	var have, miss []string
	var need, got float64
	for _, rs := range v.Skills {
		cur := x.skills[rs.Skill]
		w := rs.Weight
		if w <= 0 {
			w = 1
		}
		need += w
		got += w * math.Min(1, cur/math.Max(rs.Level, 1))
		name := x.cat.SkillName(rs.Skill)
		if cur >= rs.Level {
			have = append(have, name)
		} else {
			miss = append(miss, fmt.Sprintf("%s (%s из %s)", name, lvl(cur), lvl(rs.Level)))
			e.Gaps = append(e.Gaps, domain.SkillGap{Skill: rs.Skill, Name: name, Current: cur, Required: rs.Level, Weight: rs.Weight})
		}
	}
	if len(have) > 0 {
		x.add(e, "plus", "Требования, которые вы уже закрываете: %s.", strings.Join(limitStr(have, 4), ", "))
	}
	if len(miss) > 0 {
		x.add(e, "minus", "Подтянуть: %s.", strings.Join(limitStr(miss, 3), ", "))
	}
	if v.Level == "internship" || v.Level == "trainee" {
		x.add(e, "plus", "Позиция для начинающих — опыт не обязателен.")
	}
	if x.p.City != "" && v.City != "" && v.Format != "remote" {
		if strings.EqualFold(x.p.City, v.City) {
			x.add(e, "plus", "В вашем городе — %s.", v.City)
		} else {
			x.add(e, "minus", "Город — %s, а вы указали %s.", v.City, x.p.City)
		}
	}
	if v.Format == "remote" {
		x.add(e, "info", "Удалённая работа.")
	}
	if matching.PersonalSign(x.p.Ratings, "vacancy", v.ID) < 0 {
		x.add(e, "minus", "Вы отметили, что вакансия не нравится.")
	}
	ready := 0.0
	if need > 0 {
		ready = got / need
	}
	e.Fit = fitOf(ready)
	e.Summary = fmt.Sprintf("По навыкам вы готовы примерно на %.0f%%.", ready*100)
	return e, nil
}

func (x *explainer) formatReason(e *Explanation, format, what string) {
	pref := x.p.PreferFormat
	switch {
	case format == "online":
		if pref == "online" {
			x.add(e, "plus", "%s онлайн — как вам удобно.", what)
		}
	case pref == "online" && format == "offline":
		x.add(e, "minus", "%s очный, а вы учитесь только онлайн.", what)
	case pref == "offline" && format == "offline":
		x.add(e, "plus", "%s очный — как вы предпочитаете.", what)
	}
}

func (x *explainer) crowdReason(e *Explanation, kind, id, what string) {
	r := x.cat.Rating(kind, id)
	q, ok := r.Quality()
	if !ok {
		return
	}
	switch {
	case q >= 0.6:
		x.add(e, "plus", "Студенты оценивают %s хорошо: %d из %d отметили, что нравится.", what, r.Likes, r.Likes+r.Dislikes)
	case q <= 0.4:
		x.add(e, "minus", "Студенты оценивают %s сдержанно: %d из %d отметили, что не нравится.", what, r.Dislikes, r.Likes+r.Dislikes)
	}
}

func fitByReasons(e *Explanation, relevant bool) string {
	plus, minus := 0, 0
	for _, r := range e.Reasons {
		switch r.Type {
		case "plus":
			plus++
		case "minus":
			minus++
		}
	}
	switch {
	case !relevant:
		return "low"
	case minus == 0 || plus >= 2*minus:
		return "high"
	}
	return "medium"
}

func (x *explainer) skillList(ids []string) string {
	var names []string
	for _, id := range ids {
		names = append(names, x.cat.SkillName(id))
	}
	sort.Strings(names)
	return strings.Join(limitStr(names, 3), ", ")
}

func roleTitles(ms []matching.RoleMatch) string {
	var t []string
	for _, m := range ms {
		t = append(t, "«"+m.Title+"»")
	}
	if len(t) == 0 {
		return "роли пока не определены"
	}
	return strings.Join(t, ", ")
}

func limitStr(xs []string, n int) []string {
	if len(xs) > n {
		return xs[:n]
	}
	return xs
}

func weeksText(from, to int) string {
	if from == to || to == 0 {
		return fmt.Sprintf("неделя %d", from)
	}
	return fmt.Sprintf("недели %d–%d", from, to)
}

func firstSentence(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, ".!?"); i > 0 && i < 200 {
		return s[:i+1]
	}
	if len([]rune(s)) > 200 {
		return string([]rune(s)[:200]) + "…"
	}
	return s
}
