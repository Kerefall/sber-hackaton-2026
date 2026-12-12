package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
	"github.com/pulse/career-assistant/internal/metrics"
	"github.com/pulse/career-assistant/internal/storage"
)

// ---------- Уведомления студента ----------

type NotificationList struct {
	Notifications []domain.Notification `json:"notifications"`
	Unread        int                   `json:"unread"`
}

func (s *Service) Notifications(ctx context.Context, userID string, unreadOnly bool, limit int) (*NotificationList, error) {
	list, unread, err := s.store.ListNotifications(ctx, userID, unreadOnly, limit)
	if err != nil {
		return nil, err
	}
	return &NotificationList{Notifications: list, Unread: unread}, nil
}

func (s *Service) MarkNotificationsRead(ctx context.Context, userID string, ids []string) (int64, error) {
	for _, id := range ids {
		if !isUUID(id) {
			return 0, fmt.Errorf("%w: некорректный id уведомления %q", domain.ErrValidation, id)
		}
	}
	return s.store.MarkNotificationsRead(ctx, userID, ids)
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if r != '-' {
				return false
			}
		case !strings.ContainsRune("0123456789abcdefABCDEF", r):
			return false
		}
	}
	return true
}

// ---------- Еженедельный дайджест ----------

type DigestStep struct {
	TrajectoryID string `json:"trajectory_id"`
	StepID       string `json:"step_id"`
	Title        string `json:"title"`
	Kind         string `json:"kind"`
	Status       string `json:"status"`
	Overdue      bool   `json:"overdue"`
}

type DigestTrajectory struct {
	ID       string       `json:"id"`
	Title    string       `json:"title"`
	Progress float64      `json:"progress"`
	Pace     *domain.Pace `json:"pace,omitempty"`
}

type DigestEvent struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	StartsAt   time.Time `json:"starts_at"`
	Registered bool      `json:"registered"`         // уже записан
	Status     string    `json:"status,omitempty"`   // registered | waitlisted
	Position   int       `json:"position,omitempty"` // место в листе ожидания
}

type DigestVacancy struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Company  string  `json:"company"`
	Coverage float64 `json:"coverage"`
	URL      string  `json:"url,omitempty"`
}

type Digest struct {
	WeekOf       string             `json:"week_of"` // понедельник недели, YYYY-MM-DD
	Trajectories []DigestTrajectory `json:"trajectories"`
	ThisWeek     []DigestStep       `json:"this_week"`
	Events       []DigestEvent      `json:"events"`
	NewVacancies []DigestVacancy    `json:"new_vacancies"`
	Text         string             `json:"text"`
}

// Digest собирает план недели: шаги принятых траекторий, мероприятия ближайших 7 дней
// (свои записи и рекомендованные) и новые вакансии под профиль за последнюю неделю.
func (s *Service) Digest(ctx context.Context, userID string, now time.Time) (*Digest, error) {
	cat, p, skills, _, err := s.studentContext(ctx, userID)
	if err != nil {
		return nil, err
	}
	trajs, err := s.store.ListTrajectories(ctx, userID, "active")
	if err != nil {
		return nil, err
	}
	regs, err := s.store.ListUserRegistrations(ctx, userID)
	if err != nil {
		return nil, err
	}
	for i := range trajs {
		s.enrich(cat, &trajs[i])
	}
	d := buildDigest(cat, p, skills, trajs, regs, now)
	return d, nil
}

func buildDigest(cat *matching.Catalog, p *domain.StudentProfile, skills map[string]float64, trajs []domain.Trajectory,
	regs []domain.EventRegistration, now time.Time) *Digest {
	d := &Digest{WeekOf: mondayOf(now).Format("2006-01-02"), Trajectories: []DigestTrajectory{}, ThisWeek: []DigestStep{},
		Events: []DigestEvent{}, NewVacancies: []DigestVacancy{}}
	roleIDs := map[string]bool{}
	for i := range trajs {
		t := &trajs[i]
		roleIDs[t.RoleID] = true
		d.Trajectories = append(d.Trajectories, DigestTrajectory{ID: t.ID, Title: t.Title, Progress: t.Progress, Pace: t.Pace})
		cur := 1
		if t.Pace != nil {
			cur = t.Pace.CurrentWeek
		}
		for _, st := range t.Steps {
			if st.Status == "done" || st.Status == "skipped" || st.Kind == domain.StepEvent {
				continue
			}
			overdue := st.WeekTo > 0 && st.WeekTo < cur
			if st.WeekFrom <= cur || overdue {
				d.ThisWeek = append(d.ThisWeek, DigestStep{TrajectoryID: t.ID, StepID: st.ID, Title: st.Title, Kind: string(st.Kind), Status: st.Status, Overdue: overdue})
			}
		}
	}
	// если траектория не принята — ориентируемся на лучшие роли профиля
	if len(roleIDs) == 0 {
		for _, m := range matching.RankRolesWith(cat, p, skills, nil) {
			if len(roleIDs) == 3 {
				break
			}
			roleIDs[m.RoleID] = true
		}
	}

	weekAhead := now.Add(7 * 24 * time.Hour)
	mine := map[string]bool{}
	for _, r := range regs {
		if r.EventStartsAt == nil || r.EventStartsAt.Before(now) || r.EventStartsAt.After(weekAhead) {
			continue
		}
		if r.Status != "registered" && r.Status != "waitlisted" {
			continue
		}
		mine[r.EventID] = true
		d.Events = append(d.Events, DigestEvent{ID: r.EventID, Title: r.EventTitle, StartsAt: *r.EventStartsAt, Registered: true, Status: r.Status, Position: r.Position})
	}
	// рекомендации: мероприятия по ролям студента в ближайшие 14 дней, на которые он ещё не записан
	var rec []DigestEvent
	for _, e := range cat.Events {
		if mine[e.ID] || e.StartsAt.Before(now) || e.StartsAt.After(now.Add(14*24*time.Hour)) {
			continue
		}
		for _, rid := range e.RoleIDs {
			if roleIDs[rid] {
				rec = append(rec, DigestEvent{ID: e.ID, Title: e.Title, StartsAt: e.StartsAt})
				break
			}
		}
	}
	sort.Slice(rec, func(a, b int) bool { return rec[a].StartsAt.Before(rec[b].StartsAt) })
	if len(rec) > 2 {
		rec = rec[:2]
	}
	d.Events = append(d.Events, rec...)

	// новые вакансии за неделю, где профиль уже покрывает заметную часть требований
	for rid := range roleIDs {
		for _, v := range matching.PickVacancies(cat, rid, skills, p, 10) {
			if v.Vacancy.PublishedAt.Before(now.Add(-7*24*time.Hour)) || v.Coverage < 0.4 {
				continue
			}
			d.NewVacancies = append(d.NewVacancies, DigestVacancy{ID: v.ID, Title: v.Title, Company: v.Company, Coverage: v.Coverage, URL: v.Vacancy.URL})
		}
	}
	sort.Slice(d.NewVacancies, func(a, b int) bool { return d.NewVacancies[a].Coverage > d.NewVacancies[b].Coverage })
	if len(d.NewVacancies) > 3 {
		d.NewVacancies = d.NewVacancies[:3]
	}
	d.Text = digestText(d)
	return d
}

func digestText(d *Digest) string {
	var b strings.Builder
	for _, t := range d.Trajectories {
		fmt.Fprintf(&b, "«%s» — пройдено %d%%.", t.Title, int(t.Progress*100))
		if t.Pace != nil && t.Pace.Status == "behind" {
			b.WriteString(" " + t.Pace.Hint)
		}
		b.WriteString("\n")
	}
	if len(d.ThisWeek) > 0 {
		b.WriteString("\nНа этой неделе:\n")
		for _, st := range d.ThisWeek {
			mark := "•"
			if st.Overdue {
				mark = "• (задерживается)"
			}
			fmt.Fprintf(&b, "%s %s\n", mark, st.Title)
		}
	}
	if len(d.Events) > 0 {
		b.WriteString("\nМероприятия:\n")
		for _, e := range d.Events {
			switch {
			case e.Status == "waitlisted":
				fmt.Fprintf(&b, "• %s — %s (ты в листе ожидания, место %d)\n", e.Title, fmtWhen(e.StartsAt), e.Position)
			case e.Registered:
				fmt.Fprintf(&b, "• %s — %s (ты записан)\n", e.Title, fmtWhen(e.StartsAt))
			default:
				fmt.Fprintf(&b, "• %s — %s (можно записаться)\n", e.Title, fmtWhen(e.StartsAt))
			}
		}
	}
	if len(d.NewVacancies) > 0 {
		b.WriteString("\nНовые вакансии под твой профиль:\n")
		for _, v := range d.NewVacancies {
			fmt.Fprintf(&b, "• %s — %s: ты подходишь на %d%%\n", v.Title, v.Company, int(v.Coverage*100))
		}
	}
	if b.Len() == 0 {
		return "На этой неделе по плану ничего нет. Загляни в диалог — подберём следующий шаг."
	}
	return strings.TrimSpace(b.String())
}

func mondayOf(t time.Time) time.Time {
	if loc, err := time.LoadLocation("Europe/Moscow"); err == nil {
		t = t.In(loc)
	}
	wd := (int(t.Weekday()) + 6) % 7 // понедельник = 0
	y, m, day := t.AddDate(0, 0, -wd).Date()
	return time.Date(y, m, day, 0, 0, 0, 0, t.Location())
}

// ---------- Фоновый планировщик ----------

type NotifyStats struct {
	Students     int `json:"students"`
	Reminders    int `json:"event_reminders"`
	Behind       int `json:"behind"`
	Digests      int `json:"digests"`
	NewVacancies int `json:"new_vacancies"`
	StaleSteps   int `json:"stale_steps"`
	Applications int `json:"applications"`
	StaffTasks   int `json:"staff_tasks"`
}

// RunNotifier периодически создаёт напоминания. Безопасен при нескольких экземплярах сервиса:
// каждое уведомление имеет уникальный dedup_key, повтор просто не вставится.
func (s *Service) RunNotifier(ctx context.Context, every time.Duration) {
	if every <= 0 {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if st, err := s.NotifyTick(ctx, time.Now(), false); err != nil {
			if ctx.Err() != nil {
				return
			}
			s.log.Warn("notifier tick failed", "err", err)
		} else if st.Reminders+st.Behind+st.Digests+st.NewVacancies+st.StaleSteps+st.Applications+st.StaffTasks > 0 {
			s.log.Info("notifications created", "reminders", st.Reminders, "behind", st.Behind, "digests", st.Digests, "vacancies", st.NewVacancies, "stale", st.StaleSteps, "applications", st.Applications, "staff_tasks", st.StaffTasks)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// NotifyTick — один проход планировщика. forceDigest — собрать дайджест вне понедельника
// (для ручного запуска куратором и проверки).
func (s *Service) NotifyTick(ctx context.Context, now time.Time, forceDigest bool) (*NotifyStats, error) {
	st := &NotifyStats{}
	add := func(n domain.Notification, counter *int) error {
		ok, err := s.store.AddNotification(ctx, &n)
		if err != nil {
			return err
		}
		if ok {
			*counter++
			metrics.Notifications.Inc(n.Kind)
		}
		return nil
	}

	// 1. Напоминания о мероприятиях в ближайшие 24 часа
	regs, err := s.store.RegistrationsStartingBetween(ctx, now, now.Add(24*time.Hour))
	if err != nil {
		return nil, err
	}
	for _, r := range regs {
		if err := add(domain.Notification{
			UserID: r.UserID, Kind: "event_reminder", RefKind: "event", RefID: r.EventID, DedupKey: "event_reminder:" + r.ID,
			Title: "Скоро мероприятие: " + r.EventTitle,
			Body:  fmt.Sprintf("Начало %s. Подготовь 2–3 вопроса о реальной работе — так встреча даст больше. Если не получается прийти, отмени запись: место достанется следующему.", fmtWhen(*r.EventStartsAt)),
		}, &st.Reminders); err != nil {
			return nil, err
		}
	}

	students, err := s.store.NotifiableStudents(ctx)
	if err != nil {
		return nil, err
	}
	notifiable := map[string]bool{}
	for _, uid := range students {
		notifiable[uid] = true
	}

	// 1a. Устаревшие шаги в планах: одно уведомление на траекторию, пока шаг не обновят
	stale, err := s.store.StaleSteps(ctx, 5000)
	if err != nil {
		return nil, err
	}
	perTraj := map[string][]storage.StaleStep{}
	var order []string
	for _, x := range stale {
		if !notifiable[x.UserID] || x.TrajStatus != "active" { // предложенные планы студент ещё не выбрал
			continue
		}
		if perTraj[x.TrajectoryID] == nil {
			order = append(order, x.TrajectoryID)
		}
		perTraj[x.TrajectoryID] = append(perTraj[x.TrajectoryID], x)
	}
	for _, tid := range order {
		xs := perTraj[tid]
		ids := make([]string, 0, len(xs))
		for _, x := range xs {
			ids = append(ids, x.StepID)
		}
		sort.Strings(ids)
		first := xs[0]
		body := fmt.Sprintf("«%s»: %s.", first.Title, staleWords[first.Reason])
		if len(xs) > 1 {
			body = fmt.Sprintf("%s И ещё %d %s.", body, len(xs)-1, plural(len(xs)-1, "шаг", "шага", "шагов"))
		}
		if err := add(domain.Notification{
			UserID: first.UserID, Kind: "stale_steps", RefKind: "trajectory", RefID: tid,
			DedupKey: "stale:" + tid + ":" + shortHash(strings.Join(ids, ",")),
			Title:    "В плане есть устаревшие шаги",
			Body:     body + " Нажми «Обновить план» — подберём замену из каталога, пройденное не изменится.",
		}, &st.StaleSteps); err != nil {
			return nil, err
		}
	}
	// 1b. Отклики: напоминание о следующем шаге за сутки и предложение уточнить статус, если ответа нет
	due, err := s.store.ApplicationsWithStepBetween(ctx, now, now.Add(24*time.Hour))
	if err != nil {
		return nil, err
	}
	for _, a := range due { // трекер студент ведёт сам — напоминаем всем, а не только тем, у кого есть план
		step := a.NextStep
		if step == "" {
			step = "следующий шаг по отклику"
		}
		if err := add(domain.Notification{
			UserID: a.UserID, Kind: "application_step", RefKind: "application", RefID: a.ID,
			DedupKey: fmt.Sprintf("app_step:%s:%d", a.ID, a.NextStepAt.Unix()),
			Title:    "Скоро: " + step,
			Body:     fmt.Sprintf("%s — %s. Если это собеседование, порепетируйте его в тренажёре.", applicationLabel(a), fmtWhen(*a.NextStepAt)),
		}, &st.Applications); err != nil {
			return nil, err
		}
	}
	waiting, err := s.store.ApplicationsWaiting(ctx, now.Add(-followUpAfter))
	if err != nil {
		return nil, err
	}
	for _, a := range waiting {
		days := int(now.Sub(a.StatusChangedAt).Hours() / 24)
		if err := add(domain.Notification{
			UserID: a.UserID, Kind: "application_followup", RefKind: "application", RefID: a.ID,
			DedupKey: fmt.Sprintf("app_follow:%s:%d", a.ID, a.StatusChangedAt.Unix()),
			Title:    "Отклик без ответа: " + applicationLabel(a),
			Body: fmt.Sprintf("Прошло %d %s. Напишите рекрутеру: коротко напомните о себе и спросите, на каком этапе отбор. "+
				"Если ответили — обновите статус в трекере.", days, plural(days, "день", "дня", "дней")),
		}, &st.Applications); err != nil {
			return nil, err
		}
	}
	// 1c. Задачи кураторов: в день срока (и позже, если пропущено) — напоминание исполнителю, один раз на срок
	tasks, err := s.store.StaffTasksDue(ctx, mskToday(now))
	if err != nil {
		return nil, err
	}
	for _, t := range tasks {
		body := t.Body
		if r := []rune(body); len(r) > 300 {
			body = string(r[:300]) + "…"
		}
		if err := add(domain.Notification{
			UserID: t.AssigneeID, Kind: "staff_task_due", RefKind: "staff_note", RefID: t.ID,
			DedupKey: "task_due:" + t.ID + ":" + t.DueOn.Format("2006-01-02"),
			Title:    "Задача по студенту: " + t.StudentName,
			Body:     "Срок — " + t.DueOn.Format("02.01.2006") + ". " + body,
		}, &st.StaffTasks); err != nil {
			return nil, err
		}
	}
	st.Students = len(students)
	monday := mondayOf(now)
	digestDue := forceDigest || now.Sub(monday) >= 9*time.Hour // понедельник с 9:00 и до конца недели (догонит пропущенный)
	week := monday.Format("2006-01-02")
	for _, uid := range students {
		if ctx.Err() != nil {
			return st, ctx.Err()
		}
		d, err := s.Digest(ctx, uid, now)
		if err != nil {
			s.log.Warn("digest", "user", uid, "err", err)
			continue
		}
		// 2. Отставание от плана — не чаще раза в неделю на траекторию
		for _, t := range d.Trajectories {
			if t.Pace == nil || t.Pace.Status != "behind" || t.Pace.WeeksBehind < 2 {
				continue
			}
			if err := add(domain.Notification{
				UserID: uid, Kind: "step_overdue", RefKind: "trajectory", RefID: t.ID, DedupKey: "behind:" + t.ID + ":" + week,
				Title: "План съехал — давай его обновим",
				Body:  t.Pace.Hint + " Нажми «Перестроить» в траектории — пройденное сохранится, сроки пересчитаются.",
			}, &st.Behind); err != nil {
				return nil, err
			}
		}
		// 3. Новые вакансии — каждая один раз
		for _, v := range d.NewVacancies {
			if v.Coverage < 0.5 {
				continue
			}
			if err := add(domain.Notification{
				UserID: uid, Kind: "new_vacancy", RefKind: "vacancy", RefID: v.ID, DedupKey: "vacancy:" + v.ID + ":" + uid,
				Title: "Новая вакансия: " + v.Title,
				Body:  fmt.Sprintf("%s. Твой профиль уже покрывает около %d%% требований — посмотри, чего не хватает, через разбор вакансии.", v.Company, int(v.Coverage*100)),
			}, &st.NewVacancies); err != nil {
				return nil, err
			}
		}
		// 4. Дайджест недели — один раз в неделю, если есть о чём рассказать
		if digestDue && (len(d.ThisWeek) > 0 || len(d.Events) > 0 || len(d.NewVacancies) > 0) {
			if err := add(domain.Notification{
				UserID: uid, Kind: "weekly_digest", RefKind: "digest", RefID: week, DedupKey: "digest:" + uid + ":" + week,
				Title: "План на неделю", Body: d.Text,
			}, &st.Digests); err != nil {
				return nil, err
			}
		}
	}
	return st, nil
}

func applicationLabel(a storage.Application) string {
	switch {
	case a.Title != "" && a.Company != "":
		return a.Title + " в " + a.Company
	case a.Title != "":
		return a.Title
	}
	return a.Company
}

// shortHash — короткий стабильный отпечаток для ключей дедупликации.
func shortHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:6])
}
