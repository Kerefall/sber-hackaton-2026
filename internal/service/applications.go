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
	"github.com/pulse/career-assistant/internal/storage"
)

// Трекер откликов: студент отмечает, куда откликнулся, и двигает отклик по статусам.
// Переход в «собеседование», «оффер» и «принят» сам записывает итог — его не нужно вносить дважды.

const (
	maxApplicationsPerUser = 300
	followUpAfter          = 10 * 24 * time.Hour // столько ждём ответа, прежде чем предложить уточнить статус
)

var applicationStatuses = []string{"saved", "applied", "interview", "offer", "accepted", "rejected", "withdrawn"}

var applicationStatusRu = map[string]string{
	"saved": "сохранено", "applied": "отклик отправлен", "interview": "собеседование", "offer": "оффер",
	"accepted": "принят", "rejected": "отказ", "withdrawn": "отозван",
}

func validStatus(st string) bool {
	_, ok := applicationStatusRu[st]
	return ok
}

func closedStatus(st string) bool { return st == "accepted" || st == "rejected" || st == "withdrawn" }

// ApplicationInput — новый отклик: вакансия платформы или компания с должностью.
type ApplicationInput struct {
	VacancyID  string `json:"vacancy_id"`
	RoleID     string `json:"role_id"`
	Company    string `json:"company"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	Kind       string `json:"kind"`   // internship | job; по умолчанию — по вакансии или названию
	Status     string `json:"status"` // по умолчанию applied
	AppliedOn  string `json:"applied_on"`
	NextStep   string `json:"next_step"`
	NextStepAt string `json:"next_step_at"` // RFC 3339 или ГГГГ-ММ-ДД (тогда 10:00 по Москве)
	Note       string `json:"note"`
}

// ApplicationPatch — изменение отклика; поле nil не меняется, пустая строка в next_step_at снимает напоминание.
type ApplicationPatch struct {
	Status     *string `json:"status"`
	Company    *string `json:"company"`
	Title      *string `json:"title"`
	URL        *string `json:"url"`
	NextStep   *string `json:"next_step"`
	NextStepAt *string `json:"next_step_at"`
	Note       *string `json:"note"`
}

// ApplicationView — отклик с подсказкой, что делать дальше.
type ApplicationView struct {
	storage.Application
	StatusTitle   string `json:"status_title"`
	DaysInStatus  int    `json:"days_in_status"`
	Waiting       bool   `json:"waiting"` // отправлен давно и без ответа
	VacancyClosed bool   `json:"vacancy_closed,omitempty"`
	Hint          string `json:"hint,omitempty"`
}

// ApplicationBoard — все отклики студента и короткая сводка.
type ApplicationBoard struct {
	Applications []ApplicationView `json:"applications"`
	ByStatus     map[string]int    `json:"by_status"`
	Active       int               `json:"active"`
	ResponseRate *float64          `json:"response_rate"` // доля отправленных, на которые ответили (собеседование или отказ)
	Summary      string            `json:"summary"`
}

// ApplicationResult — ответ на создание или изменение отклика.
type ApplicationResult struct {
	Application     ApplicationView `json:"application"`
	OutcomesAdded   []string        `json:"outcomes_added"`
	Message         string          `json:"message"`
	InterviewRoleID string          `json:"interview_role_id,omitempty"` // для кнопки «Порепетировать собеседование»
}

func (s *Service) Applications(ctx context.Context, userID string) (*ApplicationBoard, error) {
	list, err := s.store.ListApplications(ctx, userID)
	if err != nil {
		return nil, err
	}
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	b := &ApplicationBoard{Applications: make([]ApplicationView, 0, len(list)), ByStatus: map[string]int{}}
	sent, answered := 0, 0
	for _, a := range list {
		v := applicationView(a, cat.Vacancy(a.VacancyID), a.VacancyID != "", now)
		b.Applications = append(b.Applications, v)
		b.ByStatus[a.Status]++
		if !closedStatus(a.Status) && a.Status != "saved" {
			b.Active++
		}
		if reachedAny(a.History, "applied", "interview", "offer", "accepted", "rejected") {
			sent++
			if reachedAny(a.History, "interview", "offer", "accepted", "rejected") {
				answered++
			}
		}
	}
	// сначала то, что требует действия
	sort.SliceStable(b.Applications, func(i, j int) bool {
		return urgency(b.Applications[i]) > urgency(b.Applications[j])
	})
	if sent > 0 {
		r := round2(float64(answered) / float64(sent))
		b.ResponseRate = &r
	}
	b.Summary = boardSummary(b, sent, answered)
	return b, nil
}

func urgency(v ApplicationView) int {
	switch {
	case v.NextStepAt != nil && !closedStatus(v.Status) && time.Until(*v.NextStepAt) < 72*time.Hour:
		return 3
	case v.Waiting:
		return 2
	case !closedStatus(v.Status):
		return 1
	}
	return 0
}

func boardSummary(b *ApplicationBoard, sent, answered int) string {
	if len(b.Applications) == 0 {
		return "Откликов пока нет. Добавьте вакансию, на которую откликнулись, — напомню о следующем шаге и уточнении статуса."
	}
	parts := []string{fmt.Sprintf("%d %s", len(b.Applications), plural(len(b.Applications), "отклик", "отклика", "откликов"))}
	if n := b.ByStatus["interview"]; n > 0 {
		parts = append(parts, fmt.Sprintf("%d на этапе собеседования", n))
	}
	if n := b.ByStatus["offer"]; n > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", n, plural(n, "оффер", "оффера", "офферов")))
	}
	text := strings.Join(parts, ", ") + "."
	if sent > 0 {
		text += fmt.Sprintf(" Ответили на %d из %d отправленных.", answered, sent)
	}
	waiting := 0
	for _, v := range b.Applications {
		if v.Waiting {
			waiting++
		}
	}
	if waiting > 0 {
		text += fmt.Sprintf(" %d %s без ответа больше 10 дней — можно вежливо уточнить статус.", waiting, plural(waiting, "отклик", "отклика", "откликов"))
	}
	return text
}

func reachedAny(h []storage.StatusChange, statuses ...string) bool {
	for _, c := range h {
		for _, st := range statuses {
			if c.Status == st {
				return true
			}
		}
	}
	return false
}

func applicationView(a storage.Application, v *domain.Vacancy, hadVacancy bool, now time.Time) ApplicationView {
	out := ApplicationView{Application: a, StatusTitle: applicationStatusRu[a.Status]}
	out.DaysInStatus = int(now.Sub(a.StatusChangedAt).Hours() / 24)
	out.Waiting = a.Status == "applied" && now.Sub(a.StatusChangedAt) >= followUpAfter && (a.NextStepAt == nil || a.NextStepAt.Before(now))
	out.VacancyClosed = hadVacancy && (v == nil || !v.IsActive)
	switch {
	case a.NextStepAt != nil && !closedStatus(a.Status) && a.NextStepAt.After(now):
		step := a.NextStep
		if step == "" {
			step = "следующий шаг"
		}
		out.Hint = fmt.Sprintf("%s — %s.", upperFirst(step), fmtWhen(*a.NextStepAt))
	case out.Waiting:
		out.Hint = fmt.Sprintf("Ответа нет %d %s. Напишите рекрутеру: коротко напомните о себе и спросите, на каком этапе отбор.",
			out.DaysInStatus, plural(out.DaysInStatus, "день", "дня", "дней"))
	case a.Status == "saved" && out.VacancyClosed:
		out.Hint = "Вакансия уже закрыта — отклик можно убрать."
	case a.Status == "saved":
		out.Hint = "Сравните требования вакансии со своим профилем в разборе вакансии и отправьте отклик."
	case a.Status == "interview":
		out.Hint = "Порепетируйте собеседование: вопросы подберутся под роль."
	case a.Status == "offer":
		out.Hint = "Сравните задачи, рост и условия; если примете — отметьте «принят»."
	}
	return out
}

func upperFirst(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[:1])) + string(r[1:])
}

func (s *Service) AddApplication(ctx context.Context, userID string, in ApplicationInput) (*ApplicationResult, error) {
	if !s.allowWrite(ctx, userID) {
		return nil, domain.ErrRateLimited
	}
	a := &storage.Application{UserID: userID, Company: strings.TrimSpace(in.Company), Title: strings.TrimSpace(in.Title),
		RoleID: strings.TrimSpace(in.RoleID), NextStep: strings.TrimSpace(in.NextStep), Note: strings.TrimSpace(in.Note)}
	a.Status = strings.TrimSpace(in.Status)
	if a.Status == "" {
		a.Status = "applied"
	}
	if !validStatus(a.Status) {
		return nil, fmt.Errorf("%w: status — одно из %s", domain.ErrValidation, strings.Join(applicationStatuses, ", "))
	}
	var err error
	if a.URL, err = cleanURL(in.URL); err != nil {
		return nil, err
	}
	if err := checkApplicationText(a.Company, a.Title, a.NextStep, a.Note); err != nil {
		return nil, err
	}
	if a.NextStepAt, err = parseNextStep(in.NextStepAt, time.Now()); err != nil {
		return nil, err
	}
	today := mskToday(time.Now())
	if d := strings.TrimSpace(in.AppliedOn); d != "" {
		t, err := time.Parse("2006-01-02", d)
		if err != nil || t.After(today) || t.Before(today.AddDate(-2, 0, 0)) {
			return nil, fmt.Errorf("%w: applied_on — дата ГГГГ-ММ-ДД, не в будущем и не старше двух лет", domain.ErrValidation)
		}
		a.AppliedOn = &t
	} else if a.Status != "saved" {
		a.AppliedOn = &today
	}

	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	var vac *domain.Vacancy
	if id := strings.TrimSpace(in.VacancyID); id != "" {
		if vac = cat.Vacancy(id); vac == nil {
			return nil, fmt.Errorf("%w: вакансия %q не найдена", domain.ErrNotFound, id)
		}
		a.VacancyID = vac.ID
		if a.Company == "" {
			a.Company = vac.Company
		}
		if a.Title == "" {
			a.Title = vac.Title
		}
		if a.RoleID == "" {
			a.RoleID = vac.RoleID
		}
		if a.URL == "" {
			a.URL = vac.URL
		}
	}
	if a.RoleID != "" && cat.Role(a.RoleID) == nil {
		return nil, fmt.Errorf("%w: роль %q не найдена", domain.ErrNotFound, a.RoleID)
	}
	if a.Company == "" && a.Title == "" {
		return nil, fmt.Errorf("%w: укажите вакансию платформы или компанию и должность", domain.ErrValidation)
	}
	switch k := strings.TrimSpace(in.Kind); {
	case k == "internship" || k == "job":
		a.Kind = k
	case k != "":
		return nil, fmt.Errorf("%w: kind — internship или job", domain.ErrValidation)
	case vac != nil && vac.Level == "internship", looksLikeInternship(a.Title):
		a.Kind = "internship"
	default:
		a.Kind = "job"
	}
	// история: отклик, созданный сразу на этапе собеседования, считается и отправленным
	now := time.Now()
	if a.Status != "saved" && a.Status != "applied" && a.Status != "withdrawn" {
		a.History = append(a.History, storage.StatusChange{Status: "applied", At: now})
	}
	a.History = append(a.History, storage.StatusChange{Status: a.Status, At: now})
	claim := missingOutcomes(a)
	a.OutcomeKinds = append(a.OutcomeKinds, claim...)

	if n, err := s.store.CountApplications(ctx, userID); err != nil {
		return nil, err
	} else if n >= maxApplicationsPerUser {
		return nil, fmt.Errorf("%w: в трекере уже %d откликов — удалите закрытые, чтобы добавить новый", domain.ErrConflict, maxApplicationsPerUser)
	}
	if err := s.store.AddApplication(ctx, a); err != nil {
		return nil, err
	}
	return s.applicationResult(ctx, a, vac, "", claim), nil
}

func (s *Service) UpdateApplication(ctx context.Context, userID, id string, p ApplicationPatch) (*ApplicationResult, error) {
	if !isUUID(id) {
		return nil, domain.ErrNotFound
	}
	if !s.allowWrite(ctx, userID) {
		return nil, domain.ErrRateLimited
	}
	var prev string
	var claim []string
	now := time.Now()
	a, err := s.store.UpdateApplication(ctx, userID, id, func(a *storage.Application) error {
		prev = a.Status
		if p.Status != nil {
			st := strings.TrimSpace(*p.Status)
			if !validStatus(st) {
				return fmt.Errorf("%w: status — одно из %s", domain.ErrValidation, strings.Join(applicationStatuses, ", "))
			}
			if st != a.Status {
				if a.Status == "saved" && st != "applied" && st != "withdrawn" {
					a.History = append(a.History, storage.StatusChange{Status: "applied", At: now})
				}
				if a.Status == "saved" && st != "withdrawn" && a.AppliedOn == nil {
					t := mskToday(now)
					a.AppliedOn = &t
				}
				if len(a.History) >= 50 {
					return fmt.Errorf("%w: у отклика слишком много смен статуса", domain.ErrConflict)
				}
				a.Status = st
				a.History = append(a.History, storage.StatusChange{Status: st, At: now})
				if closedStatus(st) { // закрытому отклику напоминания не нужны
					a.NextStepAt = nil
				}
			}
		}
		set := func(dst *string, v *string) {
			if v != nil {
				*dst = strings.TrimSpace(*v)
			}
		}
		set(&a.Company, p.Company)
		set(&a.Title, p.Title)
		set(&a.NextStep, p.NextStep)
		set(&a.Note, p.Note)
		if p.URL != nil {
			u, err := cleanURL(*p.URL)
			if err != nil {
				return err
			}
			a.URL = u
		}
		if err := checkApplicationText(a.Company, a.Title, a.NextStep, a.Note); err != nil {
			return err
		}
		if a.Company == "" && a.Title == "" {
			return fmt.Errorf("%w: у отклика должны остаться компания или должность", domain.ErrValidation)
		}
		if p.NextStepAt != nil {
			t, err := parseNextStep(*p.NextStepAt, now)
			if err != nil {
				return err
			}
			a.NextStepAt = t
		}
		if closedStatus(a.Status) {
			a.NextStepAt = nil
		}
		claim = missingOutcomes(a)
		a.OutcomeKinds = append(a.OutcomeKinds, claim...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	changedFrom := ""
	if prev != a.Status {
		changedFrom = prev
	}
	return s.applicationResult(ctx, a, cat.Vacancy(a.VacancyID), changedFrom, claim), nil
}

func (s *Service) DeleteApplication(ctx context.Context, userID, id string) error {
	if !isUUID(id) {
		return domain.ErrNotFound
	}
	return s.store.DeleteApplication(ctx, userID, id)
}

// missingOutcomes — какие итоги отклик уже заслужил, но ещё не записал.
func missingOutcomes(a *storage.Application) []string {
	want := []string{}
	if reachedAny(a.History, "interview", "offer", "accepted") {
		want = append(want, "interview")
	}
	if reachedAny(a.History, "offer", "accepted") {
		want = append(want, "offer")
	}
	if reachedAny(a.History, "accepted") {
		want = append(want, a.Kind) // internship | job
	}
	var out []string
	for _, k := range want {
		has := false
		for _, h := range a.OutcomeKinds {
			has = has || h == k
		}
		if !has {
			out = append(out, k)
		}
	}
	return out
}

// applicationResult записывает заработанные итоги и собирает ответ. Сбой записи итога не отменяет
// изменение отклика: он попадает в журнал, а отклик остаётся в новом статусе.
func (s *Service) applicationResult(ctx context.Context, a *storage.Application, vac *domain.Vacancy, changedFrom string, claim []string) *ApplicationResult {
	res := &ApplicationResult{OutcomesAdded: []string{}}
	// Отклик уже сохранён: итог дописываем, даже если клиент закрыл вкладку.
	ctx = context.WithoutCancel(ctx)
	for _, kind := range claim {
		in := OutcomeInput{Kind: kind, Company: a.Company, Title: a.Title, RoleID: a.RoleID, VacancyID: a.VacancyID,
			Note: "Из трекера откликов"}
		if vac == nil {
			in.VacancyID = "" // вакансию сняли с платформы — итог всё равно записываем
		}
		if _, err := s.recordOutcome(ctx, a.UserID, in); err != nil {
			s.log.Warn("outcome from application", "application", a.ID, "kind", kind, "err", err)
			if uerr := s.store.UnclaimApplicationOutcome(ctx, a.ID, kind); uerr != nil {
				s.log.Error("unclaim application outcome", "application", a.ID, "kind", kind, "err", uerr)
			}
			continue
		}
		res.OutcomesAdded = append(res.OutcomesAdded, kind)
	}
	res.Application = applicationView(*a, vac, a.VacancyID != "", time.Now())
	if a.Status == "interview" && a.RoleID != "" {
		res.InterviewRoleID = a.RoleID
	}
	res.Message = applicationMessage(a, changedFrom, len(res.OutcomesAdded) > 0)
	return res
}

func applicationMessage(a *storage.Application, changedFrom string, recorded bool) string {
	where := ""
	if a.Company != "" {
		where = " в " + a.Company
	}
	note := ""
	if recorded {
		note = " Результат записан в «Итоги»."
	}
	switch a.Status {
	case "saved":
		return "Вакансия сохранена. Когда отправите отклик, отметьте это — напомню уточнить статус, если ответа долго не будет."
	case "applied":
		if changedFrom == "" || changedFrom == "saved" {
			return "Отклик" + where + " отмечен. Если за 10 дней не ответят, напомню вежливо уточнить статус."
		}
		return "Статус обновлён: отклик отправлен."
	case "interview":
		return "Приглашение на собеседование" + where + " — уже результат!" + note + " Порепетируйте: вопросы подберутся под роль."
	case "offer":
		return "Поздравляем с оффером" + where + "!" + note + " Если примете его, отметьте «принят»."
	case "accepted":
		what := "работой"
		if a.Kind == "internship" {
			what = "стажировкой"
		}
		return "Поздравляем со " + what + where + "!" + note + " Опыт добавлен в портфолио и резюме."
	case "rejected":
		return rejectionReply
	default:
		return "Отклик закрыт."
	}
}

func looksLikeInternship(title string) bool {
	t := strings.ToLower(title)
	return strings.Contains(t, "стаж") || strings.Contains(t, "intern") || strings.Contains(t, "практикант")
}

func cleanURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(raw) > 500 {
		return "", fmt.Errorf("%w: url — ссылка http(s) до 500 символов", domain.ErrValidation)
	}
	return raw, nil
}

func checkApplicationText(company, title, nextStep, note string) error {
	if utf8.RuneCountInString(company) > 200 || utf8.RuneCountInString(title) > 200 || utf8.RuneCountInString(nextStep) > 200 {
		return fmt.Errorf("%w: компания, должность и следующий шаг — до 200 символов", domain.ErrValidation)
	}
	if utf8.RuneCountInString(note) > 2000 {
		return fmt.Errorf("%w: заметка — до 2000 символов", domain.ErrValidation)
	}
	return nil
}

// parseNextStep понимает RFC 3339 и дату без времени (тогда 10:00 по Москве). Пустая строка — без напоминания.
func parseNextStep(raw string, now time.Time) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		d, err2 := time.Parse("2006-01-02", raw)
		if err2 != nil {
			return nil, fmt.Errorf("%w: next_step_at — дата ГГГГ-ММ-ДД или время RFC 3339", domain.ErrValidation)
		}
		loc, lerr := time.LoadLocation("Europe/Moscow")
		if lerr != nil {
			loc = time.FixedZone("MSK", 3*3600)
		}
		t = time.Date(d.Year(), d.Month(), d.Day(), 10, 0, 0, 0, loc)
	}
	if t.Before(now.Add(-48*time.Hour)) || t.After(now.AddDate(1, 0, 0)) {
		return nil, fmt.Errorf("%w: next_step_at — в пределах года и не в прошлом", domain.ErrValidation)
	}
	return &t, nil
}

// ApplicationAnalytics — воронка откликов для куратора.
type ApplicationAnalytics struct {
	storage.ApplicationStats
	InterviewRate *float64              `json:"interview_rate"` // доля отправленных, дошедших до собеседования
	OfferRate     *float64              `json:"offer_rate"`     // доля собеседований, дошедших до оффера
	Companies     []storage.CompanyStat `json:"companies"`
	Summary       string                `json:"summary"`
}

func (s *Service) ApplicationAnalytics(ctx context.Context) (*ApplicationAnalytics, error) {
	st, companies, err := s.store.ApplicationStats(ctx)
	if err != nil {
		return nil, err
	}
	out := &ApplicationAnalytics{ApplicationStats: *st, Companies: companies}
	if st.Applied > 0 {
		r := round2(float64(st.Interview) / float64(st.Applied))
		out.InterviewRate = &r
	}
	if st.Interview > 0 {
		r := round2(float64(st.Offer) / float64(st.Interview))
		out.OfferRate = &r
	}
	switch {
	case st.Applications == 0:
		out.Summary = "Студенты пока не ведут отклики в трекере."
	case st.Applied == 0:
		out.Summary = fmt.Sprintf("%d %s в трекере, но ни один ещё не отправлен.", st.Applications, plural(st.Applications, "отклик", "отклика", "откликов"))
	default:
		out.Summary = fmt.Sprintf("%d %s отправили %d %s; до собеседования дошли %d, до оффера — %d.",
			st.Students, plural(st.Students, "студент", "студента", "студентов"), st.Applied,
			plural(st.Applied, "отклик", "отклика", "откликов"), st.Interview, st.Offer)
		if st.MedianDaysResp != nil {
			out.Summary += fmt.Sprintf(" Медиана ожидания ответа — %.0f %s.", *st.MedianDaysResp, plural(int(*st.MedianDaysResp+0.5), "день", "дня", "дней"))
		}
	}
	return out, nil
}
