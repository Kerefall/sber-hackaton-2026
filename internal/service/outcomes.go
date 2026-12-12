package service

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/metrics"
	"github.com/pulse/career-assistant/internal/storage"
)

// OutcomeInput — что студент сообщает о своём результате.
type OutcomeInput struct {
	Kind         string `json:"kind"` // interview | internship | offer | job
	Company      string `json:"company"`
	Title        string `json:"title"`
	RoleID       string `json:"role_id"`
	VacancyID    string `json:"vacancy_id"` // вакансия платформы, если нашёл через неё
	TrajectoryID string `json:"trajectory_id"`
	HappenedOn   string `json:"happened_on"` // ГГГГ-ММ-ДД, по умолчанию сегодня
	Note         string `json:"note"`
}

var outcomeKinds = map[string]string{
	"interview": "interview", "собеседование": "interview", "приглашение": "interview",
	"internship": "internship", "стажировка": "internship",
	"offer": "offer", "оффер": "offer",
	"job": "job", "работа": "job",
}

var outcomeNames = map[string]string{
	"interview": "приглашение на собеседование", "internship": "стажировка", "offer": "оффер", "job": "работа",
}

// OutcomeResult — сохранённый итог и что с ним произошло.
type OutcomeResult struct {
	Outcome   *storage.Outcome `json:"outcome"`
	Portfolio bool             `json:"added_to_portfolio"`
	Message   string           `json:"message"`
}

// MSKDate — дата по Москве в виде ГГГГ-ММ-ДД (для имён файлов выгрузок).
func MSKDate(now time.Time) string { return mskToday(now).Format("2006-01-02") }

func mskToday(now time.Time) time.Time {
	if loc, err := time.LoadLocation("Europe/Moscow"); err == nil {
		now = now.In(loc)
	}
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}

// AddOutcome записывает итог студента. Вакансия платформы подставляет компанию, должность и роль;
// без указанной траектории итог привязывается к активной траектории (той же роли, если есть).
// maxOutcomesPerUser — потолок итогов на студента: защищает портфолио и аналитику от засорения.
const maxOutcomesPerUser = 100

func (s *Service) AddOutcome(ctx context.Context, userID string, in OutcomeInput) (*OutcomeResult, error) {
	if !s.allowWrite(ctx, userID) {
		return nil, domain.ErrRateLimited
	}
	return s.recordOutcome(ctx, userID, in)
}

// recordOutcome — запись итога без лимита частоты (его уже проверил вызывающий: форма или трекер откликов).
func (s *Service) recordOutcome(ctx context.Context, userID string, in OutcomeInput) (*OutcomeResult, error) {
	kind, ok := outcomeKinds[strings.ToLower(strings.TrimSpace(in.Kind))]
	if !ok {
		return nil, fmt.Errorf("%w: kind — interview, internship, offer или job", domain.ErrValidation)
	}
	o := &storage.Outcome{UserID: userID, Kind: kind, Company: strings.TrimSpace(in.Company), Title: strings.TrimSpace(in.Title),
		Note: strings.TrimSpace(in.Note), RoleID: strings.TrimSpace(in.RoleID), TrajectoryID: strings.TrimSpace(in.TrajectoryID)}
	if utf8.RuneCountInString(o.Company) > 200 || utf8.RuneCountInString(o.Title) > 200 {
		return nil, fmt.Errorf("%w: компания и должность — до 200 символов", domain.ErrValidation)
	}
	if utf8.RuneCountInString(o.Note) > 2000 {
		return nil, fmt.Errorf("%w: комментарий — до 2000 символов", domain.ErrValidation)
	}
	today := mskToday(time.Now())
	o.HappenedOn = today
	if d := strings.TrimSpace(in.HappenedOn); d != "" {
		t, err := time.Parse("2006-01-02", d)
		if err != nil {
			return nil, fmt.Errorf("%w: happened_on — дата в формате ГГГГ-ММ-ДД", domain.ErrValidation)
		}
		if t.After(today) {
			return nil, fmt.Errorf("%w: дата не может быть в будущем", domain.ErrValidation)
		}
		if t.Before(today.AddDate(-5, 0, 0)) {
			return nil, fmt.Errorf("%w: дата слишком давняя — укажите результат за последние 5 лет", domain.ErrValidation)
		}
		o.HappenedOn = t
	}

	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	if id := strings.TrimSpace(in.VacancyID); id != "" {
		v := cat.Vacancy(id)
		if v == nil {
			return nil, fmt.Errorf("%w: вакансия %q не найдена", domain.ErrNotFound, id)
		}
		o.VacancyID, o.ViaPlatform = v.ID, true
		if o.Company == "" {
			o.Company = v.Company
		}
		if o.Title == "" {
			o.Title = v.Title
		}
		if o.RoleID == "" {
			o.RoleID = v.RoleID
		}
	}
	if o.RoleID != "" && cat.Role(o.RoleID) == nil {
		return nil, fmt.Errorf("%w: роль %q не найдена", domain.ErrNotFound, o.RoleID)
	}
	if o.Title == "" && o.RoleID != "" {
		o.Title = cat.Role(o.RoleID).Title
	}
	if o.Company == "" && o.Title == "" {
		return nil, fmt.Errorf("%w: укажите компанию, должность или вакансию платформы", domain.ErrValidation)
	}

	if o.TrajectoryID != "" {
		t, err := s.store.GetTrajectory(ctx, o.TrajectoryID)
		if err != nil || t.UserID != userID {
			return nil, fmt.Errorf("%w: траектория не найдена", domain.ErrNotFound)
		}
	} else if ts, err := s.store.ListTrajectories(ctx, userID, "active"); err == nil && len(ts) > 0 {
		o.TrajectoryID = ts[0].ID
		for _, t := range ts {
			if o.RoleID != "" && t.RoleID == o.RoleID {
				o.TrajectoryID = t.ID
				break
			}
		}
	}

	if prev, err := s.store.ListOutcomes(ctx, userID); err != nil {
		return nil, err
	} else if len(prev) >= maxOutcomesPerUser {
		return nil, fmt.Errorf("%w: записано уже %d итогов — удалите лишние, чтобы добавить новый", domain.ErrConflict, maxOutcomesPerUser)
	}
	if err := s.store.AddOutcome(ctx, o); err != nil {
		return nil, err
	}
	metrics.Outcomes.Inc(kind)
	res := &OutcomeResult{Outcome: o}

	// Стажировка и работа — опыт: он попадает в портфолио и резюме.
	if kind == "internship" || kind == "job" {
		label := map[string]string{"internship": "Стажировка", "job": "Работа"}[kind]
		title := label
		if o.Title != "" {
			title += ": " + o.Title
		}
		if o.Company != "" {
			title += " в " + o.Company
		}
		var skills []string
		if r := cat.Role(o.RoleID); r != nil {
			for _, rs := range r.Skills {
				if len(skills) < 5 {
					skills = append(skills, rs.Skill)
				}
			}
		}
		added, err := s.store.AddPortfolioItem(ctx, &domain.PortfolioItem{UserID: userID, Kind: "experience", Title: title,
			Description: o.Note, Skills: skills, Source: "outcome", RefKind: "outcome", RefID: o.ID, OccurredAt: o.HappenedOn})
		if err == nil {
			res.Portfolio = added
		}
	}
	res.Message = outcomeMessage(kind, o)
	return res, nil
}

func outcomeMessage(kind string, o *storage.Outcome) string {
	where := ""
	if o.Company != "" {
		where = " в " + o.Company
	}
	switch kind {
	case "interview":
		return "Отлично, приглашение" + where + " — уже результат! Порепетируйте в тренажёре собеседования: вопросы подберутся под роль."
	case "internship":
		return "Поздравляем со стажировкой" + where + "! Она добавлена в портфолио и резюме."
	case "offer":
		return "Поздравляем с оффером" + where + "! Если решите принять его, отметьте и выход на работу — так мы поймём, какие траектории работают."
	default:
		return "Поздравляем с работой" + where + "! Опыт добавлен в портфолио и резюме."
	}
}

func (s *Service) ListOutcomes(ctx context.Context, userID string) ([]storage.Outcome, error) {
	return s.store.ListOutcomes(ctx, userID)
}

func (s *Service) DeleteOutcome(ctx context.Context, userID, id string) error {
	if !isUUID(id) {
		return domain.ErrNotFound
	}
	return s.store.DeleteOutcome(ctx, userID, id)
}

// OutcomeAnalytics — какие траектории приводят к результату.
type OutcomeAnalytics struct {
	ByKind  []storage.OutcomeKindStat `json:"by_kind"`
	ByRole  []OutcomeRoleRow          `json:"by_role"`
	Summary string                    `json:"summary"`
}

type OutcomeRoleRow struct {
	storage.OutcomeRoleStat
	Conversion float64 `json:"conversion"` // доля принявших план, кто получил стажировку, оффер или работу
}

func (s *Service) OutcomeAnalytics(ctx context.Context) (*OutcomeAnalytics, error) {
	kinds, roles, err := s.store.OutcomeStats(ctx)
	if err != nil {
		return nil, err
	}
	out := &OutcomeAnalytics{ByKind: kinds, ByRole: make([]OutcomeRoleRow, 0, len(roles))}
	accepted, with := 0, 0
	for _, r := range roles {
		row := OutcomeRoleRow{OutcomeRoleStat: r}
		if r.Accepted > 0 {
			row.Conversion = round2(float64(r.WithOutcome) / float64(r.Accepted))
		}
		accepted += r.Accepted
		with += r.WithOutcome
		out.ByRole = append(out.ByRole, row)
	}
	switch {
	case accepted == 0:
		out.Summary = "Пока никто не принял траекторию — сравнивать нечего."
	case with == 0:
		out.Summary = fmt.Sprintf("Траекторию принял%s %d %s, о стажировке, оффере или работе пока никто не сообщил.",
			plural(accepted, "", "и", "и"), accepted, plural(accepted, "студент", "студента", "студентов"))
	default:
		out.Summary = fmt.Sprintf("Из %d %s %d %s к стажировке, офферу или работе (%.0f%%).",
			accepted, plural(accepted, "принятой траектории", "принятых траекторий", "принятых траекторий"),
			with, plural(with, "привела", "привели", "привели"), 100*float64(with)/float64(accepted))
	}
	return out, nil
}

// OutcomeHint — в чате студент рассказал о результате; интерфейс предлагает записать его кнопкой
// (POST /outcomes). Сам чат ничего не записывает: фраза могла быть о ком-то другом.
type OutcomeHint struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
}

var outcomePhrases = []struct {
	kind    string
	phrases []string
}{
	{"offer", []string{"получил оффер", "получила оффер", "дали оффер", "сделали оффер", "пришел оффер", "прислали оффер", "получил предложение о работе", "получила предложение о работе"}},
	{"job", []string{"устроился на работу", "устроилась на работу", "взяли на работу", "приняли на работу", "вышел на работу", "вышла на работу", "нашел работу", "нашла работу", "устроился работать", "устроилась работать"}},
	{"internship", []string{"взяли на стажировку", "прошел на стажировку", "прошла на стажировку", "попал на стажировку", "попала на стажировку", "приняли на стажировку", "прошел отбор на стажировку", "прошла отбор на стажировку", "устроился на стажировку", "устроилась на стажировку", "взяли стажером", "взяли стажеркой"}},
	{"interview", []string{"пригласили на собеседование", "позвали на собеседование", "зовут на собеседование", "приглашение на собеседование", "пригласили на интервью", "позвали на интервью"}},
}

// detectOutcome узнаёт рассказ о результате: «меня взяли на стажировку», «получила оффер».
// Отрицание прямо перед фразой («не взяли») и вопросы («как получить оффер?») не считаются.
func detectOutcome(text string) *OutcomeHint {
	t := " " + strings.ToLower(strings.ReplaceAll(text, "ё", "е")) + " "
	if strings.Contains(t, "?") {
		return nil
	}
	for _, g := range outcomePhrases {
		for _, p := range g.phrases {
			i := strings.Index(t, p)
			if i < 0 {
				continue
			}
			before := strings.TrimRight(t[:i], " ")
			if strings.HasSuffix(before, " не") || strings.HasSuffix(before, " ни") || strings.HasSuffix(before, " если") ||
				strings.HasSuffix(before, " хочу") || strings.HasSuffix(before, " чтобы") {
				continue
			}
			return &OutcomeHint{Kind: g.kind, Label: outcomeNames[g.kind]}
		}
	}
	return nil
}

func outcomeHintText(h *OutcomeHint) string {
	switch h.Kind {
	case "interview":
		return "Поздравляю, приглашение на собеседование — это уже результат! Отметьте его кнопкой «Записать результат», а если хотите подготовиться — давайте порепетируем: я задам вопросы под роль и разберу ответы."
	case "internship":
		return "Ура, поздравляю со стажировкой! Отметьте её кнопкой «Записать результат» — она попадёт в портфолио и резюме, а мы увидим, какой путь к ней привёл."
	case "offer":
		return "Поздравляю с оффером! Отметьте его кнопкой «Записать результат». Если хотите, обсудим, как оценить предложение и что спросить у работодателя."
	default:
		return "Поздравляю с работой! Отметьте её кнопкой «Записать результат» — опыт попадёт в портфолио и резюме."
	}
}

func outcomeBlock(h *OutcomeHint) string {
	return "\n\n## Результат студента\nСтудент рассказал о результате: " + h.Label + ". Искренне и коротко порадуйся вместе с ним, " +
		"предложи отметить результат кнопкой «Записать результат» (её покажет интерфейс). " +
		map[string]string{
			"interview":  "Предложи порепетировать собеседование в тренажёре.",
			"internship": "Спроси, чему он хочет научиться на стажировке в первую очередь.",
			"offer":      "Предложи помочь оценить предложение: задачи, рост, условия.",
			"job":        "Спроси, что поможет ему быстрее освоиться на новом месте.",
		}[h.Kind] + " Не выдумывай подробности, которых студент не сообщал."
}

// Отказ после отбора — момент, где нужна поддержка, а не анкета.
var rejectionPhrases = []string{"не взяли", "отказали", "получил отказ", "получила отказ", "пришел отказ", "прислали отказ",
	"не прошел собеседование", "не прошла собеседование", "завалил собеседование", "завалила собеседование",
	"не прошел отбор", "не прошла отбор", "провалил собеседование", "провалила собеседование"}

func detectRejection(text string) bool {
	t := " " + strings.ToLower(strings.ReplaceAll(text, "ё", "е")) + " "
	return containsAny(t, rejectionPhrases) && !strings.Contains(t, "?")
}

const rejectionReply = "Обидно, когда долго готовишься и слышишь «нет» — это нормально, что неприятно. Отказ говорит " +
	"о конкретном отборе, а не о вас: у стажировок часто десятки кандидатов на место. Если хотите, разберём, " +
	"что можно усилить: порепетируем собеседование или сравним требования вакансии с вашим профилем."

const rejectionBlock = "\n\n## Отказ после отбора\nСтудент рассказал, что не прошёл отбор. Сначала поддержи и признай, " +
	"что это неприятно, без бодрых лозунгов. Не ищи виноватых. Потом мягко предложи один шаг: порепетировать собеседование " +
	"в тренажёре или разобрать требования вакансии. Не перечисляй его недостатки."
