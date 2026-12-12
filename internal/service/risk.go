package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/storage"
)

// Сигналы риска для куратора: кто забросил план, у кого сорваны сроки, кому нужна помощь.
// Сигналы считаются правилами по фактам из базы — без LLM, их легко объяснить студенту и куратору.

const (
	RiskHigh   = "high"
	RiskMedium = "medium"
	RiskLow    = "low"

	riskAckFor = 14 * 24 * time.Hour // отметка «связался» скрывает студента на две недели
)

type RiskSignal struct {
	Code   string `json:"code"`
	Level  string `json:"level"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
	weight int
}

type RiskAck struct {
	At   time.Time `json:"at"`
	By   string    `json:"by"`
	Note string    `json:"note"`
}

type StudentRisk struct {
	UserID       string       `json:"user_id"`
	Name         string       `json:"name"`
	Email        string       `json:"email"`
	Level        string       `json:"level"` // high | medium | low
	Score        int          `json:"score"` // для сортировки: чем больше, тем срочнее
	Signals      []RiskSignal `json:"signals"`
	Suggestion   string       `json:"suggestion"`
	LastActivity time.Time    `json:"last_activity"`
	DaysIdle     int          `json:"days_idle"`
	Ack          *RiskAck     `json:"ack,omitempty"`
	Hidden       bool         `json:"hidden"` // куратор уже связался, новых причин нет
}

type RiskReport struct {
	GeneratedAt time.Time      `json:"generated_at"`
	Students    []StudentRisk  `json:"students"`
	Counts      map[string]int `json:"counts"`  // по уровням (без скрытых)
	Signals     map[string]int `json:"signals"` // по причинам (без скрытых)
	Hidden      int            `json:"hidden"`
	Note        string         `json:"note"`
}

var levelRank = map[string]int{RiskLow: 1, RiskMedium: 2, RiskHigh: 3}

// RiskReport — студенты с признаками риска, самые срочные сверху.
func (s *Service) RiskReport(ctx context.Context, level string, includeHidden bool) (*RiskReport, error) {
	if level != "" && levelRank[level] == 0 {
		return nil, fmt.Errorf("%w: level — high, medium или low", domain.ErrValidation)
	}
	facts, err := s.store.RiskFacts(ctx, "")
	if err != nil {
		return nil, err
	}
	risks, err := s.evaluateRisks(ctx, facts, time.Now())
	if err != nil {
		return nil, err
	}
	rep := &RiskReport{GeneratedAt: time.Now().UTC(), Students: []StudentRisk{}, Counts: map[string]int{}, Signals: map[string]int{},
		Note: "Сигналы считаются по активности, темпу плана, посещениям и открытым флагам безопасности. «Связался» скрывает студента на две недели, если не появится новых причин."}
	for _, r := range risks {
		if r.Hidden {
			rep.Hidden++
			if !includeHidden {
				continue
			}
		} else {
			rep.Counts[r.Level]++
			for _, sg := range r.Signals {
				rep.Signals[sg.Code]++
			}
		}
		if level != "" && levelRank[r.Level] < levelRank[level] {
			continue
		}
		rep.Students = append(rep.Students, r)
	}
	return rep, nil
}

// StudentRisk — сигналы по одному студенту (для карточки).
func (s *Service) StudentRisk(ctx context.Context, userID string) (*StudentRisk, error) {
	facts, err := s.store.RiskFacts(ctx, userID)
	if err != nil {
		return nil, err
	}
	risks, err := s.evaluateRisks(ctx, facts, time.Now())
	if err != nil || len(risks) == 0 {
		return nil, err
	}
	return &risks[0], nil
}

// AckRisk — куратор отметил, что связался со студентом.
func (s *Service) AckRisk(ctx context.Context, curatorID, userID, note string) (*StudentRisk, error) {
	if !isUUID(userID) {
		return nil, domain.ErrNotFound
	}
	if utf8.RuneCountInString(note) > 1000 {
		return nil, fmt.Errorf("%w: заметка — до 1000 символов", domain.ErrValidation)
	}
	r, err := s.StudentRisk(ctx, userID)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, domain.ErrNotFound
	}
	codes := make([]string, 0, len(r.Signals))
	for _, sg := range r.Signals {
		codes = append(codes, sg.Code+":"+sg.Level)
	}
	if err := s.store.AckRisk(ctx, userID, curatorID, strings.TrimSpace(note), codes); err != nil {
		return nil, err
	}
	return s.StudentRisk(ctx, userID)
}

func (s *Service) evaluateRisks(ctx context.Context, facts []storage.RiskFacts, now time.Time) ([]StudentRisk, error) {
	var withPlan []string
	for _, f := range facts {
		if f.ActiveTraj > 0 {
			withPlan = append(withPlan, f.UserID)
		}
	}
	trajs, err := s.store.ActiveTrajectoriesOf(ctx, withPlan)
	if err != nil {
		return nil, err
	}
	var out []StudentRisk
	for _, f := range facts {
		r := assessRisk(f, trajs[f.UserID], now)
		if len(r.Signals) > 0 {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Hidden != out[j].Hidden {
			return !out[i].Hidden
		}
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].DaysIdle > out[j].DaysIdle
	})
	return out, nil
}

// assessRisk — чистая функция: факты → сигналы.
func assessRisk(f storage.RiskFacts, trajs []domain.Trajectory, now time.Time) StudentRisk {
	idle := int(now.Sub(f.LastActivity).Hours() / 24)
	r := StudentRisk{UserID: f.UserID, Name: f.Name, Email: f.Email, LastActivity: f.LastActivity, DaysIdle: idle, Signals: []RiskSignal{}}
	add := func(code, level, title, detail string, weight int) {
		r.Signals = append(r.Signals, RiskSignal{Code: code, Level: level, Title: title, Detail: detail, weight: weight})
	}

	if f.OpenFlags > 0 {
		add("distress", RiskHigh, "Тревожные сообщения в чате",
			fmt.Sprintf("Открытых флагов безопасности: %d (%s). Их нужно разобрать в первую очередь.", f.OpenFlags, strings.Join(f.FlagCategories, ", ")), 100)
	}
	// Нашёл стажировку или работу — пропуски и отставание от учебного плана не тревожный знак.
	if f.HasJob {
		trajs = nil
	}
	if f.ActiveTraj > 0 && !f.HasJob {
		switch {
		case idle >= 30:
			add("inactive", RiskHigh, fmt.Sprintf("Не заходит %d дней", idle), "Есть активный план, но больше месяца ни одного действия на платформе.", 60)
		case idle >= 14:
			add("inactive", RiskMedium, fmt.Sprintf("Не заходит %d дней", idle), "Есть активный план, но две недели нет активности.", 30)
		}
	}
	worst, stalled := 0, ""
	for i := range trajs {
		t := &trajs[i]
		p := computePace(t, now)
		if p != nil && p.WeeksBehind > worst {
			worst = p.WeeksBehind
		}
		if t.StartedAt != nil && now.Sub(*t.StartedAt) >= 21*24*time.Hour && doneSteps(t) == 0 {
			stalled = t.Title
		}
	}
	switch {
	case worst >= 4:
		add("behind", RiskHigh, fmt.Sprintf("Отстаёт от плана на %d нед.", worst), "Сроки сорваны: план, скорее всего, нереалистичен — стоит перестроить его вместе.", 50)
	case worst >= 2:
		add("behind", RiskMedium, fmt.Sprintf("Отстаёт от плана на %d нед.", worst), "Темп ниже запланированного.", 25)
	}
	if stalled != "" {
		add("stalled", RiskMedium, "План принят, но не начат", fmt.Sprintf("«%s»: прошло больше трёх недель, ни одного выполненного шага.", stalled), 30)
	}
	if f.NoShows60d >= 2 {
		add("no_show", RiskMedium, fmt.Sprintf("Не пришёл на %d мероприятия", f.NoShows60d), "Записывается, но не приходит — возможно, мешают нагрузка или расписание.", 20)
	}
	if !f.EverAccepted && !f.HasJob && f.UserMessages >= 3 && idle >= 7 && now.Sub(f.RegisteredAt) >= 7*24*time.Hour {
		add("no_plan", RiskLow, "Так и не выбрал траекторию", "Общался с ассистентом, но план не принял — возможно, не может определиться.", 15)
	}
	if f.LastInterview != nil && *f.LastInterview < 2.5 {
		add("interview_low", RiskLow, "Слабо проходит тренировку собеседования",
			fmt.Sprintf("Последний результат — %.1f из 5. Поможет разбор ответов с куратором.", *f.LastInterview), 10)
	}

	for _, sg := range r.Signals {
		r.Score += sg.weight
		if levelRank[sg.Level] > levelRank[r.Level] {
			r.Level = sg.Level
		}
	}
	r.Suggestion = riskSuggestion(r.Signals)

	if f.AckedAt != nil {
		r.Ack = &RiskAck{At: *f.AckedAt, By: f.AckedBy, Note: f.AckNote}
		// скрываем, только если отметка свежая и не появилось новых причин или более высокого уровня
		if now.Sub(*f.AckedAt) < riskAckFor {
			known := map[string]bool{}
			for _, c := range f.AckSignals {
				known[c] = true
			}
			r.Hidden = true
			for _, sg := range r.Signals {
				if !known[sg.Code+":"+sg.Level] {
					r.Hidden = false
				}
			}
		}
	}
	return r
}

func doneSteps(t *domain.Trajectory) int {
	n := 0
	for _, st := range t.Steps {
		if st.Status == "done" {
			n++
		}
	}
	return n
}

func riskSuggestion(signals []RiskSignal) string {
	has := map[string]bool{}
	for _, s := range signals {
		has[s.Code] = true
	}
	switch {
	case has["distress"]:
		return "Свяжитесь со студентом сегодня. Если есть угроза жизни или здоровью — действуйте по протоколу психологической службы вуза."
	case has["inactive"] && has["behind"]:
		return "Напишите лично: спросите, что мешает, и предложите перестроить план под реальную нагрузку."
	case has["inactive"]:
		return "Напишите лично и спросите, актуальна ли цель. Иногда достаточно напоминания о ближайшем шаге."
	case has["behind"]:
		return "Предложите перестроить траекторию: пройденное сохранится, сроки пересчитаются под текущий темп."
	case has["stalled"]:
		return "Помогите сделать первый шаг: выберите вместе самый короткий курс или ближайшее мероприятие."
	case has["no_show"]:
		return "Уточните, подходит ли расписание мероприятий; предложите онлайн-формат или записи."
	case has["no_plan"]:
		return "Пригласите на короткую консультацию: сравнение ролей поможет определиться."
	default:
		return "Предложите разобрать ответы тренировочного собеседования вместе."
	}
}
