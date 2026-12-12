package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/fairness"
	"github.com/pulse/career-assistant/internal/llm"
	"github.com/pulse/career-assistant/internal/matching"
	"github.com/pulse/career-assistant/internal/metrics"
	"github.com/pulse/career-assistant/internal/semantic"
	"github.com/pulse/career-assistant/internal/softskills"
)

const historyWindow = 24

// maxMessageRunes — максимальная длина реплики студента.
const maxMessageRunes = 8000

// Emitter получает события хода диалога (для SSE). Для обычного JSON-ответа используется NopEmitter.
type Emitter interface {
	Delta(text string) error
	Event(name string, data any)
}

type NopEmitter struct{}

func (NopEmitter) Delta(string) error { return nil }
func (NopEmitter) Event(string, any)  {}

type CreateSessionInput struct {
	Mode   domain.SessionMode `json:"mode"`
	RoleID string             `json:"role_id"`
}

type SessionView struct {
	Session  *domain.ChatSession  `json:"session"`
	Messages []domain.ChatMessage `json:"messages"`
}

func (s *Service) CreateSession(ctx context.Context, userID string, in CreateSessionInput) (*SessionView, error) {
	if in.Mode == "" {
		in.Mode = domain.ModeExplore
	}
	cat, p, _, _, err := s.studentContext(ctx, userID)
	if err != nil {
		return nil, err
	}
	user, err := s.store.UserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	cs := &domain.ChatSession{UserID: userID, Mode: in.Mode, State: domain.SessionState{Stage: domain.StageAcquaintance}}
	var greeting string
	switch in.Mode {
	case domain.ModeExplore:
		cs.Title = "Профориентационная беседа"
		greeting = greetingExplore(user.FullName, p)
		if p.Completeness >= 0.5 {
			cs.State.Stage = domain.StageExploration
		}
	case domain.ModeRoleplay:
		r := cat.Role(in.RoleID)
		if r == nil {
			return nil, fmt.Errorf("%w: для режима примерки нужен существующий role_id", domain.ErrValidation)
		}
		cs.RoleID = r.ID
		cs.Title = "Примерка роли: " + r.Title
		cs.State.Stage = domain.StageTryOn
		cs.State.DiscussedRoles = []string{r.ID}
		greeting = fmt.Sprintf("Привет! Сегодня я покажу тебе обычный рабочий день — %s. Никаких оценок: просто попробуй принимать решения так, как сделал бы сам. Напиши «Начнём», когда будешь готов, или задай любой вопрос о профессии.", strings.ToLower(r.Title))
	default:
		return nil, fmt.Errorf("%w: mode: explore|roleplay", domain.ErrValidation)
	}
	if err := s.store.CreateSession(ctx, cs); err != nil {
		return nil, err
	}
	msg := &domain.ChatMessage{SessionID: cs.ID, Role: "assistant", Content: greeting, Meta: map[string]any{"kind": "greeting"}}
	if err := s.store.AddMessage(ctx, msg); err != nil {
		return nil, err
	}
	return &SessionView{Session: cs, Messages: []domain.ChatMessage{*msg}}, nil
}

func greetingExplore(name string, p *domain.StudentProfile) string {
	hello := "Привет!"
	if first := strings.Fields(name); len(first) > 0 {
		hello = "Привет, " + first[0] + "!"
	}
	base := hello + " Я «Пульс» — помогу разобраться, какие профессии тебе по-настоящему подходят, и собрать конкретный план с курсами, встречами с экспертами и стажировками платформы."
	if len(p.Interests) > 0 {
		return base + fmt.Sprintf(" Вижу, тебя интересует %s. Расскажи, что именно в этом цепляет больше всего?", strings.Join(p.Interests[:min(2, len(p.Interests))], " и "))
	}
	return base + " Давай начнём с простого: чем тебе нравится заниматься, когда никто не заставляет — на учёбе или вне её?"
}

func (s *Service) ListSessions(ctx context.Context, userID string) ([]domain.ChatSession, error) {
	return s.store.ListSessions(ctx, userID)
}

func (s *Service) GetSession(ctx context.Context, userID string, role domain.UserRole, id string) (*SessionView, error) {
	cs, err := s.store.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := ensureOwner(cs.UserID, userID, role); err != nil {
		return nil, err
	}
	msgs, err := s.store.ListMessages(ctx, id, 500)
	if err != nil {
		return nil, err
	}
	return &SessionView{Session: cs, Messages: msgs}, nil
}

func (s *Service) CloseSession(ctx context.Context, userID, id string) error {
	cs, err := s.store.GetSession(ctx, id)
	if err != nil {
		return err
	}
	if cs.UserID != userID {
		return domain.ErrForbidden
	}
	cs.Status = "closed"
	return s.store.UpdateSession(ctx, cs)
}

func (s *Service) DeleteSession(ctx context.Context, userID, id string) error {
	cs, err := s.store.GetSession(ctx, id)
	if err != nil {
		return err
	}
	if cs.UserID != userID {
		return domain.ErrForbidden
	}
	return s.store.DeleteSession(ctx, id)
}

// TurnResult — результат одного хода диалога.
type TurnResult struct {
	UserMessage      *domain.ChatMessage      `json:"user_message"`
	AssistantMessage *domain.ChatMessage      `json:"assistant_message"`
	ProfileChanges   []string                 `json:"profile_changes"`
	Completeness     float64                  `json:"profile_completeness"`
	State            domain.SessionState      `json:"state"`
	Suggestions      []string                 `json:"suggestions"`
	Safety           string                   `json:"safety"`
	CatalogHits      []CatalogHit             `json:"catalog_hits"`          // найдено в каталоге по смыслу реплики
	Quiz             *softskills.QuestionView `json:"quiz,omitempty"`        // текущий вопрос мини-теста (для кнопок)
	QuizResult       *QuizResultView          `json:"quiz_result,omitempty"` // итог мини-теста
	Comparison       *RoleComparison          `json:"comparison,omitempty"`  // сравнение ролей, если студент о нём попросил
	Vacancy          *VacancyAnalysis         `json:"vacancy,omitempty"`     // разбор вставленной вакансии
	ResumeImport     *ResumeImport            `json:"resume_import,omitempty"`
	SkillChecks      []SkillCheckInfo         `json:"skill_checks,omitempty"` // предложение подтвердить навык задачами
	Outcome          *OutcomeHint             `json:"outcome,omitempty"`      // студент рассказал о стажировке, оффере, работе
	Interview        *InterviewChatView       `json:"interview,omitempty"`    // тренировочное собеседование в чате
	// Clarifications — противоречия с прежними ответами, которые ассистент уточняет в этом ходе.
	Clarifications []domain.Contradiction `json:"clarifications,omitempty"`
	// ReturnedTo — незакрытая тема, к которой ассистент вернулся в этом ходе.
	ReturnedTo string `json:"returned_to,omitempty"`
	// CatalogGap — студент спросил о том, чего в каталоге нет: ассистент сказал об этом прямо.
	CatalogGap *CatalogGap `json:"catalog_gap,omitempty"`
	// Stereotype — стереотип в реплике студента, на который ассистент ответил.
	Stereotype []fairness.Finding `json:"stereotype,omitempty"`
}

// SendMessage обрабатывает реплику студента: ответ ассистента (потоково) + параллельное
// извлечение фактов в профиль + обновление этапа диалога.
func (s *Service) SendMessage(ctx context.Context, userID, sessionID, text string, em Emitter) (*TurnResult, error) {
	text = strings.TrimSpace(text)
	// лимит с запасом: студент может вставить в чат текст вакансии целиком
	if text == "" || utf8.RuneCountInString(text) > maxMessageRunes {
		return nil, fmt.Errorf("%w: сообщение должно быть от 1 до %d символов", domain.ErrValidation, maxMessageRunes)
	}
	if !utf8.ValidString(text) {
		return nil, fmt.Errorf("%w: текст должен быть в кодировке UTF-8", domain.ErrValidation)
	}
	if !s.limiter.Allow(ctx, userID) {
		return nil, domain.ErrRateLimited
	}
	unlock, err := s.lockSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	defer unlock()

	cs, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if cs.UserID != userID {
		return nil, domain.ErrForbidden
	}
	if cs.Status == "closed" {
		return nil, fmt.Errorf("%w: сессия закрыта", domain.ErrConflict)
	}
	history, err := s.store.ListMessages(ctx, sessionID, historyWindow)
	if err != nil {
		return nil, err
	}
	userMsg := &domain.ChatMessage{SessionID: sessionID, Role: "user", Content: text}
	if err := s.store.AddMessage(ctx, userMsg); err != nil {
		return nil, err
	}
	em.Event("user_message", userMsg)

	cat, p, skills, assessments, err := s.studentContext(ctx, userID)
	if err != nil {
		return nil, err
	}
	safety := DetectSafety(text)
	isResume := cs.Mode == domain.ModeExplore && cs.State.Quiz == nil && looksLikeResume(text)
	isVacancy := cs.Mode == domain.ModeExplore && cs.State.Quiz == nil && !isResume && looksLikeVacancy(text)
	// «проверь мой SQL», «хочу подтвердить навыки» — это не мини-тест soft skills
	checkSkill, wantsCheck := "", false
	if cs.Mode == domain.ModeExplore && cs.State.Quiz == nil && !isVacancy && !isResume {
		checkSkill, wantsCheck = skillCheckRequest(cat, text)
	}
	// Тренировочное собеседование в чате: «давай порепетируем собеседование на аналитика».
	if cs.Mode == domain.ModeExplore && cs.State.Quiz == nil &&
		(cs.State.Interview != nil || (wantsInterview(text) && !isVacancy && !isResume && !wantsCheck)) {
		if safety == "none" {
			return s.interviewTurn(ctx, cs, userMsg, cat, p, text, em)
		}
		// забота важнее тренировки: при признаках стресса собеседование прерывается
		cs.State.Interview = nil
	}
	if cs.Mode == domain.ModeExplore && (cs.State.Quiz != nil || (wantsQuiz(text) && !isVacancy && !isResume && !wantsCheck)) {
		if safety == "none" {
			metrics.ChatTurns.Inc("quiz", "rules")
			return s.quizTurn(ctx, cs, userMsg, cat, p, skills, assessments, text, em)
		}
		// забота важнее теста: при признаках стресса тест прерывается, дальше — обычная поддержка
		cs.State.Quiz = nil
	}
	// Быстрые факты из текущей реплики учитываем сразу — чтобы ответ и подсказки
	// опирались на только что сказанное (LLM-извлечение уточнит их после ответа).
	heur := HeuristicExtract(cat, text)
	if isVacancy || isResume || wantsCheck {
		// просьба о проверке навыка — не рассказ о нём: уровень определят задачи, а не слова;
		// текст вакансии — не рассказ о себе: навыки и интересы из него в профиль не попадают;
		// резюме переносится в профиль отдельным разбором (с ограничением уровней самооценкой)
		heur = Extraction{Safety: heur.Safety}
	}
	compareIDs, wantsCompare := compareRequest(cat, text)
	wantsCompare = wantsCompare && !isVacancy && !isResume && !wantsCheck
	if wantsCompare {
		// «сравни X и Y» — ещё не интерес к X и Y: в понравившиеся роли не записываем
		heur.LikedRoles = nil
	}
	// противоречия ищутся по профилю до реплики; в профиль идёт последнее сказанное, а ассистент уточняет
	contra := detectContradictions(cat, p, heur)
	cs.State.Clarify = contra
	if len(contra) > 0 {
		metrics.ChatTurns.Inc("contradiction", "rules")
	}
	draft := cloneProfile(p)
	MergeExtraction(draft, heur)
	returnTo := pendingTopic(cs.State, draft)
	ComputeCompleteness(draft, hasSoftTest(assessments))
	// Семантика: близость рассказанного к ролям и элементы каталога по смыслу реплики (RAG).
	// Считается параллельно; при недоступности эмбеддингов диалог работает без неё.
	var semRoles map[string]float64
	var retrieved []semantic.Result
	if s.sem != nil {
		var swg sync.WaitGroup
		swg.Add(2)
		go func() { defer swg.Done(); semRoles = s.roleAffinity(ctx, cat, draft, text) }()
		go func() { defer swg.Done(); retrieved = s.relevantCatalog(ctx, cat, text) }()
		swg.Wait()
	}
	ranked := matching.RankRolesWith(cat, draft, skillsWith(skills, heur), semRoles)
	if len(retrieved) > 0 {
		em.Event("catalog_hits", toCatalogHits(retrieved))
	}
	// «Сравни аналитика данных и бизнес-аналитика», «что лучше: QA или frontend?» — сравнение
	// считает движок, LLM только пересказывает его цифры по-человечески.
	var cmp *RoleComparison
	if cs.Mode == domain.ModeExplore && safety == "none" && wantsCompare {
		if rids, err := resolveCompareIDs(cat, ranked, draft, compareIDs); err == nil {
			cmp = buildComparison(cat, draft, skillsWith(skills, heur), ranked, rids)
			em.Event("role_comparison", cmp)
		}
	}

	// Вставленная вакансия: требования, разрыв с профилем, курсы, похожие стажировки.
	var vac *VacancyAnalysis
	if isVacancy && safety == "none" {
		if a, err := s.analyzeVacancyText(ctx, cat, draft, skills, text, userID); err == nil {
			vac = a
			em.Event("vacancy_analysis", vac)
		}
	}

	// Вставленное резюме: навыки, образование, опыт и проекты сразу переносятся в профиль и портфолио.
	var rimp *ResumeImport
	if isResume && safety == "none" {
		pr := s.parseResume(ctx, cat, text, userID)
		if len(pr.pr.Skills) > 0 || pr.pr.University != "" || len(pr.pr.Experience) > 0 || len(pr.pr.Projects) > 0 {
			r := planResumeImport(cat, p, skills, pr.pr)
			r.Source = pr.source
			if err := s.applyResumeImport(ctx, userID, r); err != nil {
				s.log.Warn("apply resume from chat", "err", err)
			} else {
				r.Applied = true
				r.Summary = resumeImportSummary(r, true)
				rimp = r
				em.Event("resume_import", rimp)
			}
		}
	}

	// Просьба подтвердить навык: предлагаем проверку задачами (запускается кнопкой в интерфейсе).
	var checks []SkillCheckInfo
	checkOffered := false
	if wantsCheck && safety == "none" {
		if stats, err := s.store.SkillCheckStats(ctx, userID); err == nil {
			checks = skillCheckOffers(skillCheckList(cat, draft, skills, stats), checkSkill)
			checkOffered = true
			em.Event("skill_check_offer", checks)
		}
	}

	// Извлечение фактов идёт параллельно с генерацией ответа.
	// Для текста вакансии и резюме не нужно: их разбирают отдельно.
	var ex Extraction
	var wg sync.WaitGroup
	if vac == nil && rimp == nil && !checkOffered {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ex = s.extract(context.WithoutCancel(ctx), cat, p, cs, history, text, userID)
		}()
	} else {
		ex = Extraction{Safety: safety}
	}

	fallback, askedKey := s.ruleReply(cat, draft, cs, ranked, heur, text)
	if q := clarifyQuestion(contra); q != "" && cs.Mode != domain.ModeRoleplay && safety == "none" {
		fallback, askedKey = q, "clarify"
		returnTo = "" // сначала противоречие, к теме вернёмся позже
	}
	var gap *CatalogGap
	if cs.Mode != domain.ModeRoleplay && safety == "none" {
		if ans := catalogAnswer(text, retrieved); ans != "" {
			fallback, askedKey = ans, ""
		} else if ans, g := catalogGap(cat, text, ranked, time.Now()); ans != "" {
			fallback, askedKey, gap = ans, "", g
		}
	}
	// стереотип в реплике студента («девушкам не место в IT») — отвечаем по существу, без спора
	bias := fairness.CheckInput(text)
	if len(bias) > 0 && safety == "none" && cs.Mode == domain.ModeExplore {
		fallback, askedKey = fairness.Reply(bias), ""
		metrics.SafetyFlags.Inc("stereotype")
	}
	if cmp != nil {
		fallback, askedKey = ComparisonText(cmp), ""
	}
	if vac != nil {
		fallback, askedKey = VacancyText(vac), ""
	}
	if checkOffered {
		fallback, askedKey = skillCheckOfferText(checks), ""
	}
	if rimp != nil {
		fallback, askedKey = rimp.Summary+"\n\nПересобрать подбор ролей и траектории с учётом резюме?", ""
	}
	// «Меня взяли на стажировку!» — поздравить и предложить записать результат.
	var outcome *OutcomeHint
	rejected := false
	if cs.Mode == domain.ModeExplore && safety == "none" && !isVacancy && !isResume && !wantsCheck {
		if outcome = detectOutcome(text); outcome != nil {
			fallback, askedKey = outcomeHintText(outcome), ""
			em.Event("outcome_offer", outcome)
		} else if rejected = detectRejection(text); rejected {
			fallback, askedKey = rejectionReply, ""
		}
	}
	// студент ушёл от заданного вопроса — ответив ему, один раз возвращаемся к теме
	if returnTo != "" && safety == "none" && cs.Mode == domain.ModeExplore && outcome == nil && !rejected {
		switch {
		case askedKey == returnTo: // правила уже вернулись к теме
		case askedKey == "" || !strings.HasSuffix(strings.TrimSpace(fallback), "?"):
			fallback = strings.TrimSpace(fallback) + "\n\nВернусь к тому, о чём спрашивал: " + lowerFirstRune(focusQuestions[returnTo])
			askedKey = returnTo
		default:
			returnTo = "" // в ответе уже есть другой вопрос — два вопроса подряд не задаём
		}
	} else {
		returnTo = ""
	}
	var reply string
	var arm *ExperimentArm
	meta := map[string]any{"provider": s.llm.Name()}

	if safety == "crisis" {
		reply = crisisReply(s.cfg.SupportContacts)
		meta["kind"] = "safety"
		for _, w := range strings.SplitAfter(reply, " ") {
			_ = em.Delta(w)
		}
	} else {
		req := s.buildChatRequest(cat, draft, skillsWith(skills, heur), assessments, cs, ranked, retrieved, history, text, safety)
		if cmp != nil {
			req.SystemDynamic += comparisonBlock(cmp)
		}
		if vac != nil {
			req.SystemDynamic += vacancyBlock(vac)
		}
		if rimp != nil {
			req.SystemDynamic += resumeImportBlock(rimp)
		}
		if checkOffered {
			req.SystemDynamic += skillCheckBlock(checks)
		}
		if outcome != nil {
			req.SystemDynamic += outcomeBlock(outcome)
		}
		if rejected {
			req.SystemDynamic += rejectionBlock
		}
		req.SystemDynamic += gapBlock(gap)
		if len(bias) > 0 {
			req.SystemDynamic += "СТЕРЕОТИП В РЕПЛИКЕ: студент связывает выбор профессии с признаком «" + bias[0].Category +
				"». Мягко и без нотаций скажи, что решают интересы и навыки, и верни разговор к ним.\n"
		}
		req.Fallback = fallback
		req.UserID = userID
		if arm = s.applyExperiment(ctx, req.Purpose, userID, &req); arm != nil {
			meta["experiment"], meta["variant"] = arm.ExperimentID, arm.Variant
		}
		reply, _, err = s.llm.Stream(ctx, req, em.Delta)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			s.log.Warn("llm chat failed, using rule-based reply", "err", err, "session", sessionID)
			meta["fallback"] = true
			if errors.Is(err, llm.ErrRefusal) {
				meta["refusal"] = true
			}
			reply = fallback
			em.Event("reset", map[string]string{"reason": "llm_unavailable"})
			for _, w := range strings.SplitAfter(reply, " ") {
				_ = em.Delta(w)
			}
		}
		if ok, f := fairness.SafeText(reply); !ok && reply != fallback {
			// стереотипное утверждение модели студенту не показываем
			s.log.Warn("assistant reply blocked by fairness filter", "session", sessionID, "category", f[0].Category)
			metrics.SafetyFlags.Inc("bias_output")
			meta["bias_filtered"] = f[0].Category
			reply = fallback
			em.Event("reset", map[string]string{"reason": "bias_filter"})
			for _, w := range strings.SplitAfter(reply, " ") {
				_ = em.Delta(w)
			}
		}
		if safety == "distress" && !strings.Contains(reply, "112") && !strings.Contains(reply, "психолог") {
			extra := "\n\nЕсли станет совсем тяжело, ты не обязан справляться в одиночку. " + s.cfg.SupportContacts
			reply += extra
			_ = em.Delta(extra)
		}
	}
	if reply == fallback && askedKey != "" && !contains(cs.State.OpenQuestions, askedKey) {
		// ответ правилами: запоминаем заданный вопрос, чтобы не повторять его
		cs.State.OpenQuestions = append(cs.State.OpenQuestions, askedKey)
	}
	if returnTo != "" {
		cs.State.Returned = append(cs.State.Returned, returnTo)
	}
	asked, focusBefore := askedKey, cs.State.NextFocus
	turnKind, replyBy := "dialog", "llm"
	switch {
	case vac != nil:
		turnKind = "vacancy"
	case rimp != nil:
		turnKind = "resume"
	case cmp != nil:
		turnKind = "compare"
	case checkOffered:
		turnKind = "skill_check"
	}
	if reply == fallback {
		replyBy = "rules"
	}
	metrics.ChatTurns.Inc(turnKind, replyBy)
	asstMsg := &domain.ChatMessage{SessionID: sessionID, Role: "assistant", Content: reply, Meta: meta}
	if err := s.store.AddMessage(ctx, asstMsg); err != nil {
		return nil, err
	}
	em.Event("assistant_message", asstMsg)
	s.recordExposure(ctx, arm, userID, "message", []string{asstMsg.ID}, replyBy == "llm")

	wg.Wait()
	if wantsCompare {
		ex.LikedRoles = nil
	}
	if ex.Safety == "none" || ex.Safety == "" {
		ex.Safety = safety
	}
	if safety == "crisis" {
		ex.Safety = "crisis"
	}
	if ex.Safety != "none" {
		metrics.SafetyFlags.Inc(ex.Safety)
		_ = s.store.AddSafetyFlag(ctx, &domain.SafetyFlag{UserID: userID, SessionID: sessionID, Category: ex.Safety, Excerpt: truncate(text, 300)})
		cs.State.SafetyTriggered = true
	}

	var changes []string
	fresh, err := s.mutateProfile(ctx, userID, func(fp *domain.StudentProfile) error {
		changes = MergeExtraction(fp, ex)
		return nil
	})
	if err != nil {
		return nil, err
	}
	fresh.Ratings = p.Ratings
	p = fresh
	s.advanceState(ctx, cs, p, ex, text)
	cs.State.PendingTopic = nextPending(asked, focusBefore, reply, reply != fallback)
	if err := s.store.UpdateSession(ctx, cs); err != nil {
		return nil, err
	}
	finalRanked := matching.RankRolesWith(cat, p, skillsWith(skills, ex), semRoles)
	res := &TurnResult{
		UserMessage: userMsg, AssistantMessage: asstMsg, ProfileChanges: changes, Completeness: p.Completeness,
		State: cs.State, Suggestions: s.suggestions(cat, cs, finalRanked, hasSoftTest(assessments)), Safety: ex.Safety,
		CatalogHits: toCatalogHits(retrieved), Comparison: cmp, Vacancy: vac, ResumeImport: rimp, SkillChecks: checks,
		Outcome: outcome, Clarifications: contra, ReturnedTo: returnTo, CatalogGap: gap, Stereotype: bias,
	}
	if checkOffered && ex.Safety == "none" {
		res.Suggestions = []string{"Какие роли мне подходят?", "Собери мне траектории"}
	}
	if rimp != nil && ex.Safety == "none" {
		res.ProfileChanges = append(rimp.Changes, res.ProfileChanges...)
		res.Suggestions = []string{"Собери мне траектории", "Хочу подтвердить навыки задачами", "Какие роли мне подходят?"}
	}
	if vac != nil && ex.Safety == "none" {
		res.Suggestions = []string{"Собери мне траектории", "Какие курсы начать первыми?"}
		if vac.Role != nil {
			res.Suggestions = append(res.Suggestions, "Как выглядит день: "+strings.ToLower(vac.Role.Title)+"?")
		}
	}
	if cmp != nil && ex.Safety == "none" {
		res.Suggestions = []string{"Собери мне траектории", "Мне важнее интерес, чем деньги"}
		if len(cmp.Roles) > 0 {
			res.Suggestions = append(res.Suggestions, "Как выглядит день: "+strings.ToLower(cmp.Roles[0].Title)+"?")
		}
	}
	if rejected && ex.Safety == "none" {
		res.Suggestions = []string{"Давай порепетируем собеседование", "Что подтянуть, чтобы взяли?"}
	}
	if outcome != nil && ex.Safety == "none" {
		res.Suggestions = []string{"Записать результат"}
		if outcome.Kind == "interview" {
			res.Suggestions = append(res.Suggestions, "Давай порепетируем собеседование")
		}
	}
	if ex.Safety != "none" {
		// после тяжёлой реплики — без карьерных кнопок
		res.Suggestions = []string{"Хочу просто поговорить", "Давай вернёмся к выбору профессии"}
	}
	if len(changes) > 0 {
		em.Event("profile_update", map[string]any{"changes": changes, "completeness": p.Completeness, "missing": p.Missing})
	}
	em.Event("state", map[string]any{"state": cs.State, "suggestions": res.Suggestions})
	return res, nil
}

func (s *Service) advanceState(ctx context.Context, cs *domain.ChatSession, p *domain.StudentProfile, ex Extraction, text string) {
	st := &cs.State
	st.Turns++
	if ex.Mood != "" {
		st.Mood = ex.Mood
	}
	if ex.SessionSummary != "" {
		st.Summary = ex.SessionSummary
	}
	st.NextFocus = ex.NextFocus
	if st.NextFocus == "" && len(p.Missing) > 0 {
		st.NextFocus = p.Missing[0]
	}
	for _, id := range append(append([]string{}, ex.LikedRoles...), ex.DislikedRoles...) {
		if !contains(st.DiscussedRoles, id) {
			st.DiscussedRoles = append(st.DiscussedRoles, id)
		}
	}
	if cs.Title == "Профориентационная беседа" && st.Turns == 1 {
		cs.Title = truncate(text, 60)
	}
	if cs.Mode == domain.ModeRoleplay {
		if st.Turns >= 5 {
			st.ReadyForPlans = true
		}
		return
	}
	if st.Stage == domain.StageFollowUp {
		return
	}
	switch {
	case ex.ReadyForPlans || (p.Completeness >= 0.65 && st.Turns >= 3) || st.Turns >= 12:
		st.Stage = domain.StageReady
		st.ReadyForPlans = true
	case len(p.Interests) >= 2 && len(p.Values) >= 1:
		st.Stage = domain.StageTryOn
	case st.Turns >= 1:
		st.Stage = domain.StageExploration
	}
}

func (s *Service) suggestions(cat *matching.Catalog, cs *domain.ChatSession, ranked []matching.RoleMatch, hasSoft bool) []string {
	out := s.baseSuggestions(cat, cs, ranked)
	if cs.Mode == domain.ModeExplore && !hasSoft && !cs.State.QuizDone && cs.State.Turns >= 1 {
		out = append(out, QuizStartPhrase)
	}
	return out
}

func (s *Service) baseSuggestions(cat *matching.Catalog, cs *domain.ChatSession, ranked []matching.RoleMatch) []string {
	var out []string
	if cs.Mode == domain.ModeRoleplay {
		if cs.State.Turns >= 4 {
			out = append(out, "Давай подведём итог: подходит ли мне эта роль?")
		}
		return append(out, "Что в этой работе самое сложное?", "Сколько зарабатывают на старте?")
	}
	switch cs.State.Stage {
	case domain.StageAcquaintance, domain.StageExploration:
		out = append(out, "Я пока не знаю, что мне интересно", "Мне нравится работать с людьми", "Мне интересны технологии")
	case domain.StageTryOn:
		for i, m := range ranked {
			if i == 2 {
				break
			}
			out = append(out, "Как выглядит день: "+strings.ToLower(m.Title)+"?")
		}
		out = append(out, "Собери мне траектории")
		if len(ranked) >= 2 {
			out = append(out, CompareStartPhrase)
		}
	case domain.StageReady, domain.StageFollowUp:
		out = append(out, "Собери мне траектории", "Какие мероприятия с экспертами ближайшие?")
	}
	return out
}

func (s *Service) buildChatRequest(cat *matching.Catalog, p *domain.StudentProfile, skills map[string]float64, as []domain.Assessment,
	cs *domain.ChatSession, ranked []matching.RoleMatch, retrieved []semantic.Result, history []domain.ChatMessage, text, safety string) llm.Request {

	var dyn strings.Builder
	dyn.WriteString(profileBlock(cat, p, skills, as))
	dyn.WriteString("\n")
	static := promptExplore
	purpose := "chat"
	if cs.Mode == domain.ModeRoleplay {
		static, purpose = promptRoleplay, "roleplay"
		if r := cat.Role(cs.RoleID); r != nil {
			fmt.Fprintf(&dyn, "РОЛЬ ДЛЯ СИМУЛЯЦИИ: %s (%s)\nОписание: %s\nТипичный день: %s\nКлючевые навыки: ", r.Title, r.Area, r.Description, r.DayInLife)
			var names []string
			for _, rs := range r.Skills {
				names = append(names, cat.SkillName(rs.Skill))
			}
			dyn.WriteString(strings.Join(names, ", "))
			fmt.Fprintf(&dyn, "\nЗарплата на старте: %d–%d ₽. Перспективы: %s\n", r.SalaryFrom, r.SalaryTo, r.Outlook)
			fmt.Fprintf(&dyn, "Ход симуляции: %d.\n", cs.State.Turns+1)
		}
	} else {
		dyn.WriteString(catalogBlock(cat, ranked, 6))
		if rb := retrievedBlock(retrieved); rb != "" {
			dyn.WriteString("\n" + rb)
		}
		dyn.WriteString("\n" + stageGuidance(cs.State) + "\n")
		dyn.WriteString(contradictionBlock(cs.State.Clarify))
		if t := pendingTopic(cs.State, p); t != "" && len(cs.State.Clarify) == 0 {
			dyn.WriteString(returnBlock(t))
		}
		if cs.State.NextFocus != "" {
			dyn.WriteString("Что стоит мягко узнать дальше: " + cs.State.NextFocus + "\n")
		}
		if !hasSoftTest(as) && !cs.State.QuizDone {
			dyn.WriteString("Результатов теста soft skills пока нет. Прямо в этом чате можно пройти мини-тест: 8 рабочих ситуаций, около 5 минут. " +
				"Если это уместно, предложи его одной фразой; чтобы начать, студенту достаточно написать «давай тест».\n")
		}
	}
	if cs.State.Summary != "" {
		dyn.WriteString("\nКРАТКО О ДИАЛОГЕ РАНЕЕ: " + cs.State.Summary + "\n")
	}
	if safety == "distress" {
		dyn.WriteString("\nВНИМАНИЕ: студент, похоже, в сильном стрессе. Сначала поддержи его, не продолжай карьерные вопросы, пока он сам не захочет, и мягко предложи контакты поддержки.\n")
	}
	dyn.WriteString("\n" + supportBlock(s.cfg.SupportContacts))

	msgs := make([]llm.Message, 0, len(history)+1)
	for _, m := range history {
		msgs = append(msgs, llm.Message{Role: m.Role, Content: m.Content})
	}
	// история должна начинаться с реплики пользователя
	for len(msgs) > 0 && msgs[0].Role != "user" {
		if len(msgs) == 1 || msgs[0].Role == "assistant" {
			// приветствие ассистента переносим в контекст
			dyn.WriteString("\nТвоё приветствие в начале диалога: " + msgs[0].Content)
		}
		msgs = msgs[1:]
	}
	msgs = append(msgs, llm.Message{Role: "user", Content: text})
	return llm.Request{SystemStatic: static, SystemDynamic: dyn.String(), Messages: msgs, MaxTokens: 2000, Purpose: purpose}
}

// ---------- Извлечение фактов ----------

func (s *Service) extract(ctx context.Context, cat *matching.Catalog, p *domain.StudentProfile, cs *domain.ChatSession,
	history []domain.ChatMessage, text, userID string) Extraction {

	heur := HeuristicExtract(cat, text)
	var dyn strings.Builder
	dyn.WriteString("Словарь интересов: ")
	for k := range interestKeywords {
		dyn.WriteString(k + "; ")
	}
	dyn.WriteString("\nСловарь ценностей: ")
	for k := range valueKeywords {
		dyn.WriteString(k + "; ")
	}
	dyn.WriteString("\nСправочник навыков (id — название): ")
	skillIDs := make([]string, 0, len(cat.Skills))
	for id, sk := range cat.Skills {
		skillIDs = append(skillIDs, id)
		dyn.WriteString(id + " — " + sk.Name + "; ")
	}
	dyn.WriteString("\nРоли (id — название): ")
	roleIDs := make([]string, 0, len(cat.Roles))
	for _, r := range cat.Roles {
		roleIDs = append(roleIDs, r.ID)
		dyn.WriteString(r.ID + " — " + r.Title + "; ")
	}
	if cs.Mode == domain.ModeRoleplay {
		if r := cat.Role(cs.RoleID); r != nil {
			dyn.WriteString("\nСтудент сейчас примеряет роль " + r.ID + " — " + r.Title + ". Если он выражает к ней отношение, отрази это в liked_roles/disliked_roles.")
		}
	}
	dyn.WriteString("\nНезаполненные поля профиля: " + strings.Join(p.Missing, ", "))
	dyn.WriteString("\nПредыдущее резюме диалога: " + cs.State.Summary)

	var convo strings.Builder
	start := max(0, len(history)-6)
	for _, m := range history[start:] {
		who := "Студент"
		if m.Role == "assistant" {
			who = "Ассистент"
		}
		fmt.Fprintf(&convo, "%s: %s\n", who, truncate(m.Content, 600))
	}
	fmt.Fprintf(&convo, "\nПОСЛЕДНЕЕ СООБЩЕНИЕ СТУДЕНТА:\n%s", text)

	req := llm.Request{SystemStatic: promptExtract, SystemDynamic: dyn.String(),
		Messages: []llm.Message{{Role: "user", Content: convo.String()}}, MaxTokens: 3000, Purpose: "extract", Effort: "low", UserID: userID}
	raw, _, err := s.llm.CompleteJSON(ctx, req, extractionSchema(skillIDs, roleIDs))
	if err != nil {
		if !errors.Is(err, llm.ErrUnsupported) {
			s.log.Warn("llm extraction failed, using heuristics", "err", err)
		}
		return heur
	}
	var ex Extraction
	if err := json.Unmarshal(raw, &ex); err != nil {
		s.log.Warn("bad extraction json", "err", err)
		return heur
	}
	// валидация «заземления»: только известные навыки и роли
	var sk []domain.SkillLevel
	for _, x := range ex.Skills {
		if _, ok := cat.Skills[x.Skill]; ok {
			x.Level = clamp(x.Level, 1, 5)
			x.Source = "dialog"
			sk = append(sk, x)
		}
	}
	ex.Skills = sk
	ex.LikedRoles = filterRoles(cat, ex.LikedRoles)
	ex.DislikedRoles = filterRoles(cat, ex.DislikedRoles)
	// правила подстраховывают модель в вопросах безопасности
	if heur.Safety == "crisis" || (heur.Safety == "distress" && ex.Safety == "none") {
		ex.Safety = heur.Safety
	}
	return ex
}

func filterRoles(cat *matching.Catalog, ids []string) []string {
	var out []string
	for _, id := range ids {
		if cat.Role(id) != nil {
			out = append(out, id)
		}
	}
	return out
}

func strArr() map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
}

func enumArr(values []string) map[string]any {
	items := map[string]any{"type": "string"}
	if len(values) > 0 {
		items["enum"] = values
	}
	return map[string]any{"type": "array", "items": items}
}

func obj(props map[string]any) map[string]any {
	req := make([]string, 0, len(props))
	for k := range props {
		req = append(req, k)
	}
	return map[string]any{"type": "object", "properties": props, "required": req, "additionalProperties": false}
}

func extractionSchema(skillIDs, roleIDs []string) map[string]any {
	skillItem := obj(map[string]any{
		"skill":  map[string]any{"type": "string", "enum": skillIDs},
		"level":  map[string]any{"type": "number"},
		"source": map[string]any{"type": "string"},
	})
	return obj(map[string]any{
		"interests":          strArr(),
		"values":             strArr(),
		"constraints":        strArr(),
		"skills":             map[string]any{"type": "array", "items": skillItem},
		"experience":         strArr(),
		"goals":              map[string]any{"type": "string"},
		"liked_roles":        enumArr(roleIDs),
		"disliked_roles":     enumArr(roleIDs),
		"disliked_interests": strArr(),
		"course_year":        map[string]any{"type": "integer"},
		"specialty":          map[string]any{"type": "string"},
		"weekly_hours":       map[string]any{"type": "integer"},
		"prefer_format":      map[string]any{"type": "string", "enum": []string{"online", "offline", "any"}},
		"mood":               map[string]any{"type": "string", "enum": []string{"engaged", "neutral", "uncertain", "distressed"}},
		"safety":             map[string]any{"type": "string", "enum": []string{"none", "distress", "crisis"}},
		"ready_for_plans":    map[string]any{"type": "boolean"},
		"next_focus":         map[string]any{"type": "string"},
		"session_summary":    map[string]any{"type": "string"},
	})
}

func cloneProfile(p *domain.StudentProfile) *domain.StudentProfile {
	c := *p
	c.Skills = append([]domain.SkillLevel(nil), p.Skills...)
	c.Interests = append([]string(nil), p.Interests...)
	c.Values = append([]string(nil), p.Values...)
	c.Constraints = append([]string(nil), p.Constraints...)
	c.Experience = append([]string(nil), p.Experience...)
	c.LikedRoles = append([]string(nil), p.LikedRoles...)
	c.DislikedRole = append([]string(nil), p.DislikedRole...)
	c.Missing = append([]string(nil), p.Missing...)
	return &c
}

// skillsWith добавляет к карте навыков упомянутые в реплике (не понижая известные уровни).
func skillsWith(base map[string]float64, ex Extraction) map[string]float64 {
	out := make(map[string]float64, len(base)+len(ex.Skills))
	for k, v := range base {
		out[k] = v
	}
	for _, s := range ex.Skills {
		if s.Level > out[s.Skill] {
			out[s.Skill] = s.Level
		}
	}
	return out
}

func crisisReply(contacts string) string {
	return "Мне очень жаль, что тебе сейчас так тяжело. Спасибо, что написал об этом — это важно, и ты не один. " +
		"Сейчас карьерные вопросы могут подождать. Пожалуйста, поговори с тем, кто может помочь прямо сейчас: " + contacts +
		" Если хочешь, можешь просто написать мне, что происходит, — я рядом и выслушаю."
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
