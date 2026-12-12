package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/fairness"
	"github.com/pulse/career-assistant/internal/llm"
	"github.com/pulse/career-assistant/internal/matching"
	"github.com/pulse/career-assistant/internal/metrics"
	"github.com/pulse/career-assistant/internal/skillcheck"
)

type GenerateInput struct {
	SessionID string `json:"session_id"`
	Count     int    `json:"count"` // 2..3
}

type GenerateResult struct {
	Trajectories []domain.Trajectory `json:"trajectories"`
	Source       string              `json:"source"` // llm | rules | mixed
	Warnings     []string            `json:"warnings,omitempty"`
}

// GenerateTrajectories — сердце сервиса: движок подбирает кандидатов из каталога,
// LLM персонализирует их, валидатор гарантирует, что каждый шаг ссылается на реальный элемент каталога.
func (s *Service) GenerateTrajectories(ctx context.Context, userID string, in GenerateInput) (*GenerateResult, error) {
	if in.Count < 2 || in.Count > 3 {
		in.Count = 3
	}
	// генерация — самый дорогой вызов LLM: ограничиваем частоту на пользователя
	if !s.genLimiter.Allow(ctx, userID) {
		return nil, domain.ErrRateLimited
	}
	cat, p, skills, as, err := s.studentContext(ctx, userID)
	if err != nil {
		return nil, err
	}
	var cs *domain.ChatSession
	if in.SessionID != "" {
		cs, err = s.store.GetSession(ctx, in.SessionID)
		if err != nil {
			return nil, err
		}
		if cs.UserID != userID {
			return nil, domain.ErrForbidden
		}
	}
	cands := matching.BuildCandidates(cat, p, skills, in.Count, s.roleAffinity(ctx, cat, p, ""))
	if len(cands) == 0 {
		return nil, fmt.Errorf("%w: каталог ролей пуст", domain.ErrValidation)
	}
	plans := make([]domain.Trajectory, len(cands))
	for i, c := range cands {
		plans[i] = matching.RuleBasedPlan(cat, c, p)
	}
	res := &GenerateResult{Source: "rules"}
	if p.Completeness < 0.3 {
		res.Warnings = append(res.Warnings, "Профиль заполнен меньше чем на 30% — траектории будут точнее после короткой беседы с ассистентом.")
	}

	llmPlans, arm, err := s.llmPlans(ctx, cat, p, skills, as, cands, cs, userID)
	switch {
	case err == nil:
		used := 0
		for i := range plans {
			if lp, ok := llmPlans[cands[i].Pick.RoleID]; ok {
				if merged, ok := mergePlan(cat, cands[i], plans[i], lp); ok {
					matching.AddChecks(cat, cands[i], p, &merged, skillcheck.Has)
					plans[i] = merged
					used++
				}
			}
		}
		switch {
		case used == len(plans):
			res.Source = "llm"
		case used > 0:
			res.Source = "mixed"
		}
	case errors.Is(err, llm.ErrUnsupported):
	default:
		s.log.Warn("llm plan failed, using rule-based trajectories", "err", err)
		res.Warnings = append(res.Warnings, "Персонализация текста временно недоступна — показаны траектории, собранные движком каталога.")
	}

	for i := range plans {
		plans[i].UserID = userID
		if cs != nil {
			plans[i].SessionID = cs.ID
		}
	}
	if err := s.store.ReplaceProposed(ctx, userID, plans); err != nil {
		return nil, err
	}
	metrics.Trajectories.Inc(res.Source)
	if arm != nil {
		ids := make([]string, len(plans))
		for i := range plans {
			ids[i] = plans[i].ID
		}
		s.recordExposure(ctx, arm, userID, "trajectory", ids, res.Source != "rules")
	}
	for i := range plans {
		s.enrich(cat, &plans[i])
	}
	if cs != nil {
		cs.State.Stage = domain.StageFollowUp
		_ = s.store.UpdateSession(ctx, cs)
		var titles []string
		for _, t := range plans {
			titles = append(titles, "«"+t.RoleTitle+"»")
		}
		_ = s.store.AddMessage(ctx, &domain.ChatMessage{SessionID: cs.ID, Role: "assistant",
			Content: fmt.Sprintf("Я собрал для тебя траектории: %s. Посмотри их и выбери ту, что откликается сильнее, — её можно принять и отмечать прогресс по шагам. Если что-то не так, скажи, и мы пересоберём.", strings.Join(titles, ", ")),
			Meta:    map[string]any{"kind": "trajectories", "count": len(plans)}})
	}
	res.Trajectories = plans
	return res, nil
}

// ---------- LLM-персонализация ----------

type llmStep struct {
	Kind        string `json:"kind"`
	RefID       string `json:"ref_id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	WeekFrom    int    `json:"week_from"`
	WeekTo      int    `json:"week_to"`
}

type llmTrajectory struct {
	RoleID    string    `json:"role_id"`
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	Summary   string    `json:"summary"`
	Rationale string    `json:"rationale"`
	Steps     []llmStep `json:"steps"`
}

func planSchema(roleIDs []string) map[string]any {
	step := obj(map[string]any{
		"kind":        map[string]any{"type": "string", "enum": []string{"course", "event", "vacancy", "action"}},
		"ref_id":      map[string]any{"type": "string"},
		"title":       map[string]any{"type": "string"},
		"description": map[string]any{"type": "string"},
		"week_from":   map[string]any{"type": "integer"},
		"week_to":     map[string]any{"type": "integer"},
	})
	traj := obj(map[string]any{
		"role_id":   map[string]any{"type": "string", "enum": roleIDs},
		"kind":      map[string]any{"type": "string", "enum": []string{"nearest", "growth", "alternative"}},
		"title":     map[string]any{"type": "string"},
		"summary":   map[string]any{"type": "string"},
		"rationale": map[string]any{"type": "string"},
		"steps":     map[string]any{"type": "array", "items": step},
	})
	return obj(map[string]any{"trajectories": map[string]any{"type": "array", "items": traj}})
}

func (s *Service) llmPlans(ctx context.Context, cat *matching.Catalog, p *domain.StudentProfile, skills map[string]float64,
	as []domain.Assessment, cands []matching.Candidate, cs *domain.ChatSession, userID string) (map[string]llmTrajectory, *ExperimentArm, error) {

	var b strings.Builder
	b.WriteString(profileBlock(cat, p, skills, as))
	if cs != nil {
		if cs.State.Summary != "" {
			b.WriteString("\nРЕЗЮМЕ ДИАЛОГА: " + cs.State.Summary + "\n")
		}
		if msgs, err := s.store.ListMessages(ctx, cs.ID, 12); err == nil {
			b.WriteString("\nПОСЛЕДНИЕ СЛОВА СТУДЕНТА:\n")
			for _, m := range msgs {
				if m.Role == "user" {
					b.WriteString("- " + truncate(m.Content, 400) + "\n")
				}
			}
		}
	}
	now := time.Now()
	fmt.Fprintf(&b, "\nСегодня: %s. Недельная нагрузка студента: %d ч (если 0 — считай 6 ч).\n", now.Format("02.01.2006"), p.WeeklyHours)
	b.WriteString("\nКАНДИДАТЫ\n")
	roleIDs := make([]string, 0, len(cands))
	for i, c := range cands {
		r := c.Pick.Role
		roleIDs = append(roleIDs, r.ID)
		fmt.Fprintf(&b, "\n%d) role_id=%s, kind=%s, роль «%s» (%s), соответствие %d%%\n", i+1, r.ID, c.Pick.Kind, r.Title, r.Area, int(c.Pick.Score*100))
		fmt.Fprintf(&b, "   Описание: %s\n", r.Description)
		if mi := c.Pick.Matched["interests"]; len(mi) > 0 {
			fmt.Fprintf(&b, "   Совпавшие интересы: %s\n", strings.Join(mi, ", "))
		}
		if mv := c.Pick.Matched["values"]; len(mv) > 0 {
			fmt.Fprintf(&b, "   Совпавшие ценности: %s\n", strings.Join(mv, ", "))
		}
		var gaps []string
		for _, g := range c.Pick.Gaps {
			gaps = append(gaps, fmt.Sprintf("%s %.1f→%.0f", g.Name, g.Current, g.Required))
		}
		fmt.Fprintf(&b, "   Разрывы в навыках: %s\n", strings.Join(gaps, ", "))
		for _, co := range c.Courses {
			fmt.Fprintf(&b, "   course ref_id=%s «%s», %d ч, формат %s, закрывает: %s\n", co.ID, co.Title, co.Hours, co.Course.Format, strings.Join(co.Covers, ", "))
		}
		for _, e := range c.Events {
			fmt.Fprintf(&b, "   event ref_id=%s «%s», %s, эксперт %s (%s)\n", e.ID, e.Title, e.StartsAt.Format("02.01.2006"), e.ExpertName, e.ExpertPosition)
		}
		for _, v := range c.Vacancies {
			fmt.Fprintf(&b, "   vacancy ref_id=%s «%s» в %s, покрытие требований %d%%\n", v.ID, v.Title, v.Company, int(v.Coverage*100))
		}
	}
	req := llm.Request{SystemStatic: promptPlan, SystemDynamic: b.String(), Purpose: "plan", UserID: userID, MaxTokens: 12000,
		Messages: []llm.Message{{Role: "user", Content: "Составь персональные траектории для этого студента по кандидатам выше."}}}
	arm := s.applyExperiment(ctx, "plan", userID, &req)
	raw, _, err := s.llm.CompleteJSON(ctx, req, planSchema(roleIDs))
	if err != nil {
		return nil, arm, err
	}
	var out struct {
		Trajectories []llmTrajectory `json:"trajectories"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, arm, err
	}
	m := map[string]llmTrajectory{}
	for _, t := range out.Trajectories {
		m[t.RoleID] = t
	}
	return m, arm, nil
}

// mergePlan проверяет ответ модели на «галлюцинации»: каждый ref_id должен входить в набор
// кандидата; названия берутся из каталога. Если валидных шагов мало — остаётся план движка.
func mergePlan(cat *matching.Catalog, c matching.Candidate, base domain.Trajectory, lp llmTrajectory) (domain.Trajectory, bool) {
	allowed := map[string]string{} // ref_id -> kind
	for _, co := range c.Courses {
		allowed[co.ID] = "course"
	}
	for _, e := range c.Events {
		allowed[e.ID] = "event"
	}
	for _, v := range c.Vacancies {
		allowed[v.ID] = "vacancy"
	}
	var steps []domain.TrajectoryStep
	seen := map[string]bool{}
	for _, st := range lp.Steps {
		kind := domain.StepKind(st.Kind)
		ds := domain.TrajectoryStep{Kind: kind, Description: strings.TrimSpace(st.Description), WeekFrom: st.WeekFrom, WeekTo: st.WeekTo}
		if ds.WeekFrom < 1 {
			ds.WeekFrom = 1
		}
		if ds.WeekTo < ds.WeekFrom {
			ds.WeekTo = ds.WeekFrom
		}
		if ds.WeekTo > 104 {
			continue
		}
		switch kind {
		case domain.StepAction:
			ds.Title = strings.TrimSpace(st.Title)
			if ds.Title == "" {
				continue
			}
		case domain.StepCourse, domain.StepEvent, domain.StepVacancy:
			if allowed[st.RefID] != string(kind) || seen[st.RefID] {
				continue // ссылка вне каталога кандидата — отбрасываем
			}
			seen[st.RefID] = true
			ds.RefID = st.RefID
			switch kind {
			case domain.StepCourse:
				co := cat.Course(st.RefID)
				ds.Title = co.Title
				for _, sk := range co.Skills {
					ds.Skills = append(ds.Skills, sk.Skill)
				}
			case domain.StepEvent:
				e := cat.Event(st.RefID)
				ds.Title, ds.Skills = e.Title, e.Skills
			case domain.StepVacancy:
				v := cat.Vacancy(st.RefID)
				ds.Title = fmt.Sprintf("%s — %s", v.Title, v.Company)
			}
		default:
			continue
		}
		steps = append(steps, ds)
	}
	if len(steps) < 3 {
		return base, false
	}
	for i := range steps {
		steps[i].Order = i + 1
	}
	out := base
	out.Steps = steps
	out.Source = "llm"
	if t := strings.TrimSpace(lp.Title); t != "" {
		out.Title = truncate(t, 120)
	}
	if lp.Summary != "" {
		out.Summary = lp.Summary
	}
	if lp.Rationale != "" {
		out.Rationale = lp.Rationale
	}
	// стереотип в тексте модели — план модели не принимаем, остаётся план правилами
	texts := []string{out.Title, out.Summary, out.Rationale}
	for _, st := range out.Steps {
		texts = append(texts, st.Title, st.Description)
	}
	if f := fairness.CheckOutput(strings.Join(texts, "\n")); len(f) > 0 {
		metrics.ChatTurns.Inc("plan", "bias_filtered")
		return base, false
	}
	return out, true
}

// enrich дополняет шаги ссылками и датами из каталога (они не хранятся в шаге, чтобы не устаревать).
func (s *Service) enrich(cat *matching.Catalog, t *domain.Trajectory) {
	var done int
	for i := range t.Steps {
		st := &t.Steps[i]
		if st.Status == "done" {
			done++
		}
		st.Stale = stepStale(cat, st)
		switch st.Kind {
		case domain.StepCourse:
			if c := cat.Course(st.RefID); c != nil {
				st.URL, st.StartsAt = c.URL, c.StartsAt
			}
		case domain.StepEvent:
			if e := cat.Event(st.RefID); e != nil {
				st.URL = e.URL
				at := e.StartsAt
				st.StartsAt = &at
			}
		case domain.StepVacancy:
			if v := cat.Vacancy(st.RefID); v != nil {
				st.URL = v.URL
			}
		}
	}
	if len(t.Steps) > 0 {
		t.Progress = float64(int(float64(done)/float64(len(t.Steps))*100)) / 100
	}
	t.Pace = computePace(t, time.Now())
}

// ---------- Управление траекториями ----------

func (s *Service) ListTrajectories(ctx context.Context, userID, status string) ([]domain.Trajectory, error) {
	list, err := s.store.ListTrajectories(ctx, userID, status)
	if err != nil {
		return nil, err
	}
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		s.enrich(cat, &list[i])
	}
	return list, nil
}

func (s *Service) GetTrajectory(ctx context.Context, userID string, role domain.UserRole, id string) (*domain.Trajectory, error) {
	t, err := s.store.GetTrajectory(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := ensureOwner(t.UserID, userID, role); err != nil {
		return nil, err
	}
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	s.enrich(cat, t)
	return t, nil
}

func (s *Service) SetTrajectoryStatus(ctx context.Context, userID, id, status string) (*domain.Trajectory, error) {
	if status != "active" && status != "archived" && status != "proposed" {
		return nil, fmt.Errorf("%w: status: active|archived|proposed", domain.ErrValidation)
	}
	t, err := s.store.GetTrajectory(ctx, id)
	if err != nil {
		return nil, err
	}
	if t.UserID != userID {
		return nil, domain.ErrForbidden
	}
	if err := s.store.UpdateTrajectoryStatus(ctx, id, status); err != nil {
		return nil, err
	}
	return s.GetTrajectory(ctx, userID, domain.RoleStudent, id)
}

func (s *Service) SetStepStatus(ctx context.Context, userID, stepID, status string) (*domain.Trajectory, error) {
	switch status {
	case "todo", "in_progress", "done", "skipped":
	default:
		return nil, fmt.Errorf("%w: status: todo|in_progress|done|skipped", domain.ErrValidation)
	}
	st, owner, err := s.store.GetStep(ctx, stepID)
	if err != nil {
		return nil, err
	}
	if owner != userID {
		return nil, domain.ErrForbidden
	}
	if err := s.store.UpdateStepStatus(ctx, stepID, status); err != nil {
		return nil, err
	}
	// Завершённый курс повышает навыки в профиле — следующие рекомендации учтут прогресс.
	// Прирост начисляется один раз на курс: повторные отметки (и тот же курс в другой
	// траектории) уровни не накручивают.
	if status == "done" && st.Kind == domain.StepCourse {
		cat, err := s.Catalog(ctx)
		if err == nil {
			if c := cat.Course(st.RefID); c != nil {
				as, err := s.store.ListAssessments(ctx, userID)
				if err != nil {
					return nil, err
				}
				// отметка о зачёте и прирост навыков — в одной транзакции
				if _, err := s.store.CreditCourse(ctx, userID, c.ID, func(p *domain.StudentProfile) error {
					applyCourse(p, c)
					ComputeCompleteness(p, hasSoftTest(as))
					return nil
				}); err != nil {
					return nil, err
				}
				s.addAutoPortfolio(ctx, courseItem(userID, c))
			}
		}
	}
	// мини-проект из траектории попадает в портфолио — студенту останется добавить ссылку
	if status == "done" && st.Kind == domain.StepAction && strings.HasPrefix(st.Title, "Мини-проект") {
		t, _ := s.store.GetTrajectory(ctx, st.TrajectoryID)
		title := st.Title
		if t != nil && t.RoleTitle != "" {
			title = "Мини-проект: " + t.RoleTitle
		}
		s.addAutoPortfolio(ctx, domain.PortfolioItem{UserID: userID, Kind: "project", Title: title, Description: st.Description,
			Skills: st.Skills, RefKind: "step", RefID: st.ID})
	}
	return s.GetTrajectory(ctx, userID, domain.RoleStudent, st.TrajectoryID)
}

func applyCourse(p *domain.StudentProfile, c *domain.Course) {
	for _, cs := range c.Skills {
		gain := cs.Gain
		if gain <= 0 {
			gain = 1
		}
		found := false
		for i := range p.Skills {
			if p.Skills[i].Skill == cs.Skill {
				p.Skills[i].Level = clamp(p.Skills[i].Level+gain, 0, 5)
				p.Skills[i].Source = "course"
				found = true
			}
		}
		if !found {
			p.Skills = append(p.Skills, domain.SkillLevel{Skill: cs.Skill, Level: clamp(gain, 0, 5), Source: "course"})
		}
	}
}

// AddFeedback сохраняет оценку и возвращает, как она повлияет на подбор.
// Шкала: −1 / 1 — не нравится / нравится; 2..5 — звёзды (2 — плохо, 3 — нейтрально, 4–5 — хорошо).
func (s *Service) AddFeedback(ctx context.Context, f *domain.Feedback) (string, error) {
	switch f.TargetType {
	case "message", "trajectory", "step", "role", "course", "event", "vacancy":
	default:
		return "", fmt.Errorf("%w: target_type: message|trajectory|step|role|course|event|vacancy", domain.ErrValidation)
	}
	if err := normalizeFeedback(f); err != nil {
		return "", err
	}
	if utf8.RuneCountInString(f.Comment) > 2000 {
		return "", fmt.Errorf("%w: комментарий — до 2000 символов", domain.ErrValidation)
	}
	if !s.allowWrite(ctx, f.UserID) {
		return "", domain.ErrRateLimited
	}
	cat, err := s.Catalog(ctx)
	if err != nil {
		return "", err
	}
	title := ""
	switch f.TargetType {
	case "role":
		if r := cat.Role(f.TargetID); r != nil {
			title = r.Title
		}
	case "course":
		if c := cat.Course(f.TargetID); c != nil {
			title = c.Title
		}
	case "vacancy":
		if v := cat.Vacancy(f.TargetID); v != nil {
			title = v.Title
		}
	case "event":
		if e := cat.Event(f.TargetID); e != nil {
			title = e.Title
		} else if isUUID(f.TargetID) {
			title = "мероприятие" // прошедшее мероприятие тоже можно оценить
		}
	default:
		if isUUID(f.TargetID) {
			title = "-"
		}
	}
	if title == "" {
		return "", fmt.Errorf("%w: объект %s %q не найден", domain.ErrNotFound, f.TargetType, f.TargetID)
	}
	if err := s.store.AddFeedback(ctx, f); err != nil {
		return "", err
	}
	metrics.Feedback.Inc(f.TargetType, signName(f.Sign))
	return feedbackEffect(f.TargetType, title, f.Sign), nil
}

// normalizeFeedback приводит оценку к одной шкале и считает её знак.
// Способы: vote ("like" | "dislike"), stars (1..5) или прежнее rating (-1 / 1 — голос, 2..5 — звёзды).
// «1 из 5» передаётся через stars: 1 — это дизлайк.
func normalizeFeedback(f *domain.Feedback) error {
	given := 0
	for _, ok := range []bool{f.Vote != "", f.Stars != 0, f.Rating != 0} {
		if ok {
			given++
		}
	}
	if given != 1 {
		return fmt.Errorf("%w: укажите одно из полей: vote (like | dislike), stars (1..5) или rating", domain.ErrValidation)
	}
	switch {
	case f.Vote != "":
		switch strings.ToLower(strings.TrimSpace(f.Vote)) {
		case "like", "up", "+1":
			f.Rating, f.Sign = 1, 1
		case "dislike", "down", "-1":
			f.Rating, f.Sign = -1, -1
		default:
			return fmt.Errorf("%w: vote — like или dislike", domain.ErrValidation)
		}
		f.Scale = "vote"
	case f.Stars != 0:
		if f.Stars < 1 || f.Stars > 5 {
			return fmt.Errorf("%w: stars — от 1 до 5", domain.ErrValidation)
		}
		f.Rating, f.Scale, f.Sign = f.Stars, "stars", starsSign(f.Stars)
	default:
		switch {
		case f.Rating == -1 || f.Rating == 1:
			f.Scale, f.Sign = "vote", f.Rating
		case f.Rating >= 2 && f.Rating <= 5:
			f.Scale, f.Sign = "stars", starsSign(f.Rating)
		default:
			return fmt.Errorf("%w: rating: -1 или 1 (не нравится / нравится), 2..5 — звёзды; для «1 из 5» используйте stars", domain.ErrValidation)
		}
	}
	f.Vote, f.Stars = "", 0
	if f.Scale == "stars" {
		f.Stars = f.Rating
	} else if f.Sign > 0 {
		f.Vote = "like"
	} else {
		f.Vote = "dislike"
	}
	return nil
}

func starsSign(stars int) int {
	switch {
	case stars <= 2:
		return -1
	case stars >= 4:
		return 1
	}
	return 0
}

func signName(sign int) string {
	switch sign {
	case -1:
		return "dislike"
	case 1:
		return "like"
	}
	return "neutral"
}

func feedbackEffect(kind, title string, signValue int) string {
	sign := signName(signValue)
	if kind == "message" {
		return "Спасибо! Оценки ответов помогают улучшать ассистента."
	}
	if sign == "neutral" {
		return "Оценка сохранена. Нейтральная оценка на подбор не влияет."
	}
	like := sign == "like"
	q := "«" + title + "»"
	switch kind {
	case "role":
		if like {
			return "Учтём: роль " + q + " поднимется в подборе."
		}
		return "Учтём: роль " + q + " больше не будет предлагаться в новых траекториях."
	case "trajectory":
		if like {
			return "Учтём: планы по этой роли будут чуть выше в подборе."
		}
		return "Учтём: планы по этой роли опустятся в подборе. Если не устраивают шаги или сроки — нажмите «Перестроить»."
	case "course":
		if like {
			return "Учтём: курс " + q + " будет предлагаться охотнее."
		}
		return "Учтём: курс " + q + " больше не попадёт в ваши новые планы. Если его оценят плохо многие студенты, он будет реже предлагаться и другим."
	case "event":
		if like {
			return "Учтём: похожие мероприятия будут предлагаться охотнее."
		}
		return "Учтём: это мероприятие больше не попадёт в ваши планы."
	case "vacancy":
		if like {
			return "Учтём: вакансия " + q + " будет выше в подборе."
		}
		return "Учтём: вакансия " + q + " больше не будет предлагаться."
	case "step":
		if like {
			return "Учтём: такой шаг будет предлагаться охотнее."
		}
		return "Учтём: курс, мероприятие или вакансия из этого шага больше не попадут в ваши новые планы."
	}
	return "Оценка сохранена."
}
