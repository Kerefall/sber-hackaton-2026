package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
)

// ---------- Темп прохождения ----------

// computePace сравнивает план принятой траектории с календарём: неделя плана N
// соответствует N-й неделе после started_at.
func computePace(t *domain.Trajectory, now time.Time) *domain.Pace {
	if t.Status != "active" || t.StartedAt == nil {
		return nil
	}
	p := &domain.Pace{CurrentWeek: int(now.Sub(*t.StartedAt).Hours()/24/7) + 1}
	lastWeek := 0
	var firstOpen *domain.TrajectoryStep
	for i := range t.Steps {
		st := &t.Steps[i]
		if st.WeekTo > lastWeek {
			lastWeek = st.WeekTo
		}
		if st.Status == "done" || st.Status == "skipped" {
			continue
		}
		if firstOpen == nil || st.WeekFrom < firstOpen.WeekFrom {
			firstOpen = st
		}
		// мероприятия и вакансии привязаны к реальным датам, их «просрочка» — не отставание студента
		if st.Kind != domain.StepEvent && st.WeekTo > 0 && st.WeekTo < p.CurrentWeek {
			p.Overdue++
		}
	}
	if firstOpen == nil {
		p.Status, p.Hint = "finished", "Все шаги пройдены — пора обновить цель или собрать новую траекторию."
		return p
	}
	p.PlannedWeek = firstOpen.WeekFrom
	p.WeeksLeft = max(lastWeek-p.CurrentWeek+1, 0)
	switch lag := p.CurrentWeek - p.PlannedWeek; {
	case p.Overdue > 0 && lag >= 2:
		p.Status, p.WeeksBehind = "behind", lag
		p.Hint = fmt.Sprintf("Отставание около %d нед. Это нормально — перестрой траекторию под реальный темп, и план снова станет выполнимым.", lag)
	case p.Overdue > 0:
		p.Status, p.WeeksBehind = "behind", max(lag, 1)
		p.Hint = "Один шаг немного задержался. Если неделя выдалась загруженной — просто продолжай, план ещё в силе."
	case lag < -1:
		p.Status = "ahead"
		p.Hint = "Ты идёшь быстрее плана — можно взять следующий шаг раньше."
	case p.CurrentWeek == 1 && progressOf(t) == 0:
		p.Status, p.Hint = "not_started", "Первая неделя: начни с первого шага списка."
	default:
		p.Status, p.Hint = "on_track", "Идёшь по плану."
	}
	return p
}

func progressOf(t *domain.Trajectory) float64 {
	if len(t.Steps) == 0 {
		return 0
	}
	done := 0
	for _, st := range t.Steps {
		if st.Status == "done" {
			done++
		}
	}
	return float64(done) / float64(len(t.Steps))
}

// ---------- Перестройка ----------

type RebuildInput struct {
	// WeeklyHours — новая недельная нагрузка; сохраняется и в профиль.
	WeeklyHours *int `json:"weekly_hours,omitempty"`
	// RoleID — сменить цель: план пересобирается под другую роль, пройденное сохраняется.
	RoleID string `json:"role_id,omitempty"`
	// Reason — behind | less_time | more_time | change_role | progress (для аналитики и текста).
	Reason string `json:"reason,omitempty"`
}

type RebuildResult struct {
	Trajectory  *domain.Trajectory `json:"trajectory"`
	PreviousID  string             `json:"previous_id"`
	Kept        []string           `json:"kept"`    // пройденные и начатые шаги, перенесённые в новую версию
	Added       []string           `json:"added"`   // новые шаги
	Removed     []string           `json:"removed"` // шаги, которых больше нет в плане
	WeeksBefore int                `json:"weeks_before"`
	WeeksAfter  int                `json:"weeks_after"`
	Summary     string             `json:"summary"`
}

var rebuildReasons = map[string]bool{"": true, "behind": true, "less_time": true, "more_time": true, "change_role": true, "progress": true}

// RebuildTrajectory пересобирает оставшуюся часть траектории от текущего состояния студента:
// уровни навыков уже учитывают пройденные курсы, начатые шаги идут первыми, пройденные
// сохраняются как история, а сроки считаются заново от сегодняшнего дня. Старая версия
// уходит в архив со ссылкой на новую.
func (s *Service) RebuildTrajectory(ctx context.Context, userID, id string, in RebuildInput) (*RebuildResult, error) {
	if !rebuildReasons[in.Reason] {
		return nil, fmt.Errorf("%w: reason: behind|less_time|more_time|change_role|progress", domain.ErrValidation)
	}
	if in.WeeklyHours != nil && (*in.WeeklyHours < 1 || *in.WeeklyHours > 60) {
		return nil, fmt.Errorf("%w: weekly_hours 1..60", domain.ErrValidation)
	}
	old, err := s.store.GetTrajectory(ctx, id)
	if err != nil {
		return nil, err
	}
	if old.UserID != userID {
		return nil, domain.ErrForbidden
	}
	if old.Status == "archived" {
		return nil, fmt.Errorf("%w: траектория уже в архиве — перестрой актуальную версию", domain.ErrConflict)
	}
	if in.WeeklyHours != nil {
		if _, err := s.mutateProfile(ctx, userID, func(p *domain.StudentProfile) error {
			p.WeeklyHours = *in.WeeklyHours
			return nil
		}); err != nil {
			return nil, err
		}
	}
	cat, p, skills, _, err := s.studentContext(ctx, userID)
	if err != nil {
		return nil, err
	}
	roleID := old.RoleID
	if in.RoleID != "" {
		if cat.Role(in.RoleID) == nil {
			return nil, fmt.Errorf("%w: неизвестная роль %q", domain.ErrValidation, in.RoleID)
		}
		roleID = in.RoleID
	}
	if roleID == "" || cat.Role(roleID) == nil {
		return nil, fmt.Errorf("%w: роль траектории удалена из каталога — выбери новую цель (role_id)", domain.ErrValidation)
	}
	var match *matching.RoleMatch
	for _, m := range matching.RankRolesWith(cat, p, skills, nil) {
		if m.RoleID == roleID {
			m := m
			match = &m
			break
		}
	}
	if match == nil {
		return nil, fmt.Errorf("%w: роль недоступна для подбора", domain.ErrValidation)
	}
	s.enrich(cat, old)
	nt, res := rebuildPlan(cat, p, skills, old, *match, time.Now())
	nt.UserID, nt.SessionID = userID, old.SessionID
	if in.Reason != "" {
		res.Summary = rebuildReasonText(in.Reason) + " " + res.Summary
	}
	if err := s.store.ReplaceTrajectory(ctx, old.ID, nt); err != nil {
		return nil, err
	}
	s.enrich(cat, nt)
	res.Trajectory, res.PreviousID = nt, old.ID
	return res, nil
}

func rebuildReasonText(reason string) string {
	switch reason {
	case "behind":
		return "Пересобрал план под твой реальный темп."
	case "less_time":
		return "Учёл, что времени стало меньше."
	case "more_time":
		return "Учёл, что времени стало больше."
	case "change_role":
		return "Сменил цель."
	case "progress":
		return "Учёл твой прогресс."
	}
	return ""
}

// rebuildPlan — чистая функция: новая версия траектории и описание изменений.
func rebuildPlan(cat *matching.Catalog, p *domain.StudentProfile, skills map[string]float64, old *domain.Trajectory,
	m matching.RoleMatch, now time.Time) (*domain.Trajectory, *RebuildResult) {
	res := &RebuildResult{WeeksBefore: weeksLeftOf(old, now)}
	sameRole := m.RoleID == old.RoleID

	// 1. История: пройденные шаги переносятся как есть (без недель — они уже в прошлом)
	var kept, started []domain.TrajectoryStep
	usedRef := map[string]bool{}
	gapSet := map[string]bool{}
	for _, g := range m.Gaps {
		gapSet[g.Skill] = true
	}
	for _, st := range old.Steps {
		switch {
		case st.Status == "done":
			st.WeekFrom, st.WeekTo = 0, 0
			kept = append(kept, st)
		case st.Status == "in_progress" && (sameRole || (st.Kind == domain.StepCourse && coversAny(st.Skills, gapSet))):
			// при смене цели начатый курс доводим, только если он полезен и для новой роли
			started = append(started, st)
		default:
			continue
		}
		if st.RefID != "" {
			usedRef[st.RefID] = true
		}
		res.Kept = append(res.Kept, st.Title)
	}

	// 2. Новый план от текущих разрывов: курсы, которые уже начаты или пройдены, не предлагаем снова
	pick := matching.Pick{RoleMatch: m, Kind: old.Kind}
	if !sameRole {
		pick.Kind = domain.TrajectoryAlternative
	}
	var courses []matching.CourseRec
	for _, c := range matching.PickCoursesFor(cat, m.Gaps, p, 6) {
		if !usedRef[c.ID] && len(courses) < 4 {
			courses = append(courses, c)
		}
	}
	cand := matching.Candidate{
		Pick:      pick,
		Courses:   courses,
		Events:    matching.PickEvents(cat, m.RoleID, m.Gaps, 120*24*time.Hour, 2, p.Ratings),
		Vacancies: matching.PickVacancies(cat, m.RoleID, skills, p, 2),
	}
	fresh := matching.RuleBasedPlan(cat, cand, p)

	// начатые шаги — первыми, со сроком от сегодняшнего дня
	week := 1
	var plan []domain.TrajectoryStep
	for _, st := range started {
		weeks := 1
		if st.Kind == domain.StepCourse {
			if c := cat.Course(st.RefID); c != nil {
				// начатый курс: считаем, что половина пройдена
				weeks = matching.WeeksFor((c.DurationHours+1)/2, p.WeeklyHours)
			}
		}
		st.WeekFrom, st.WeekTo = week, week+weeks-1
		week += weeks
		plan = append(plan, st)
	}
	for _, st := range fresh.Steps {
		if st.RefID != "" && usedRef[st.RefID] {
			continue
		}
		// «примерить роль» нужно только при смене цели или если ещё не делали
		if st.Kind == domain.StepAction && strings.HasPrefix(st.Title, "Примерить роль") && (sameRole || hasDoneTitle(kept, st.Title)) {
			continue
		}
		if st.Kind == domain.StepAction && hasDoneTitle(kept, st.Title) && sameRole {
			continue
		}
		if st.Kind != domain.StepEvent && week > 1 {
			st.WeekFrom += week - 1
			st.WeekTo += week - 1
		}
		st.Status = "todo"
		plan = append(plan, st)
	}

	nt := fresh
	nt.Steps = nil
	for i, st := range append(kept, plan...) {
		st.ID, st.TrajectoryID, st.Order = "", "", i+1
		nt.Steps = append(nt.Steps, st)
	}
	nt.Status = old.Status
	if old.Status == "active" {
		started := now
		nt.StartedAt = &started
	}
	if sameRole && old.Source != "rules" && old.Summary != "" {
		// персональный текст LLM остаётся актуальным, если цель та же
		nt.Summary, nt.Rationale = old.Summary, old.Rationale
	}
	nt.Source = "rules"
	if sameRole && old.Source != "rules" {
		nt.Source = "mixed"
	}

	// 3. Что изменилось
	oldOpen := map[string]bool{}
	for _, st := range old.Steps {
		if st.Status != "done" && st.Status != "skipped" {
			oldOpen[st.Title] = true
		}
	}
	newTitles := map[string]bool{}
	for _, st := range plan {
		newTitles[st.Title] = true
		if !oldOpen[st.Title] {
			res.Added = append(res.Added, st.Title)
		}
	}
	for _, st := range old.Steps {
		if oldOpen[st.Title] && !newTitles[st.Title] {
			res.Removed = append(res.Removed, st.Title)
		}
	}
	res.WeeksAfter = weeksLeftOf(&nt, now)
	res.Summary = rebuildSummary(res, len(kept), m.Title, sameRole)
	return &nt, res
}

func coversAny(skills []string, set map[string]bool) bool {
	for _, s := range skills {
		if set[s] {
			return true
		}
	}
	return false
}

func hasDoneTitle(steps []domain.TrajectoryStep, title string) bool {
	for _, st := range steps {
		if st.Title == title {
			return true
		}
	}
	return false
}

// weeksLeftOf — сколько недель плана осталось от сегодняшнего дня.
func weeksLeftOf(t *domain.Trajectory, now time.Time) int {
	cur := 1
	if t.StartedAt != nil && t.Status == "active" {
		cur = int(now.Sub(*t.StartedAt).Hours()/24/7) + 1
	}
	last := 0
	for _, st := range t.Steps {
		if st.Status != "done" && st.Status != "skipped" && st.Kind != domain.StepEvent && st.WeekTo > last {
			last = st.WeekTo
		}
	}
	return max(last-cur+1, 0)
}

func rebuildSummary(r *RebuildResult, done int, role string, sameRole bool) string {
	var parts []string
	if !sameRole {
		parts = append(parts, fmt.Sprintf("Новая цель — «%s».", role))
	}
	if done > 0 {
		parts = append(parts, fmt.Sprintf("Пройденное сохранено (%d %s).", done, plural(done, "шаг", "шага", "шагов")))
	}
	switch {
	case r.WeeksBefore == 0:
		parts = append(parts, fmt.Sprintf("Осталось около %d нед.", r.WeeksAfter))
	case r.WeeksAfter < r.WeeksBefore:
		parts = append(parts, fmt.Sprintf("До цели теперь около %d нед. вместо %d.", r.WeeksAfter, r.WeeksBefore))
	case r.WeeksAfter > r.WeeksBefore:
		parts = append(parts, fmt.Sprintf("План стал длиннее: около %d нед. вместо %d — зато он выполним в твоём ритме.", r.WeeksAfter, r.WeeksBefore))
	default:
		parts = append(parts, fmt.Sprintf("Срок прежний — около %d нед.", r.WeeksAfter))
	}
	if len(r.Added) > 0 {
		parts = append(parts, fmt.Sprintf("Новых шагов: %d.", len(r.Added)))
	}
	if len(r.Removed) > 0 {
		parts = append(parts, fmt.Sprintf("Убрано лишнего: %d.", len(r.Removed)))
	}
	return strings.Join(parts, " ")
}

func plural(n int, one, few, many string) string {
	n %= 100
	if n >= 11 && n <= 14 {
		return many
	}
	switch n % 10 {
	case 1:
		return one
	case 2, 3, 4:
		return few
	}
	return many
}
