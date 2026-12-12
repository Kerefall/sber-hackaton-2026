package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/llm"
	"github.com/pulse/career-assistant/internal/matching"
	"github.com/pulse/career-assistant/internal/softskills"
)

// Мини-тест soft skills в диалоге: для студентов без результатов внешнего теста.
// Ситуационные вопросы подбираются под навыки, важные для ближайших студенту ролей;
// ответ можно дать кнопкой, буквой или своими словами. Итог сохраняется как обычный
// результат теста (source = pulse-minitest) и сразу влияет на подбор ролей.

const quizSource = "pulse-minitest"

// minAnswersPerSkill — сколько ситуаций должны измерить навык, чтобы он попал в результат.
const minAnswersPerSkill = 2

// QuizStartPhrase — реплика, которой клиент начинает тест по кнопке.
const QuizStartPhrase = "Давай пройдём мини-тест soft skills"

// wantsQuiz — студент просит начать тест.
func wantsQuiz(text string) bool {
	t := strings.ToLower(strings.ReplaceAll(text, "ё", "е"))
	if containsAny(t, []string{"soft skill", "софт скил", "софт-скил", "мини-тест", "минитест", "мини тест"}) {
		return !isNegative(t)
	}
	// «тест» отдельным словом: «хочу стать тестировщиком» — не просьба о тесте
	hasWord := false
	for _, w := range strings.Fields(matching.NormalizeText(t)) {
		if w == "тест" || w == "теста" || w == "тесту" || w == "тестом" || w == "тестик" {
			hasWord = true
		}
	}
	return hasWord && !isNegative(t) &&
		containsAny(t, []string{"давай", "пройд", "пройт", "хочу", "начн", "начать", "запусти", "можно"})
}

// QuizResultView — итог мини-теста с интерпретацией и тем, как он изменил подбор ролей.
type QuizResultView struct {
	AssessmentID string           `json:"assessment_id"`
	TakenAt      time.Time        `json:"taken_at"`
	Answered     int              `json:"answered"`
	Skipped      int              `json:"skipped"`
	Scores       []QuizSkillView  `json:"scores"`
	Strengths    []QuizSkillView  `json:"strengths"`
	Growth       []QuizGrowthView `json:"growth"`
	RolesBefore  []RoleRank       `json:"roles_before,omitempty"`
	RolesAfter   []RoleRank       `json:"roles_after,omitempty"`
	Note         string           `json:"note"`
}

type QuizSkillView struct {
	Skill    string  `json:"skill"`
	Name     string  `json:"name"`
	Score    float64 `json:"score"` // 0..100
	Level    float64 `json:"level"` // 0..5, как в профиле
	Answered int     `json:"answered,omitempty"`
}

type QuizGrowthView struct {
	QuizSkillView
	Tip     string       `json:"tip"`
	Courses []CatalogRef `json:"courses"`
}

type CatalogRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Hours int    `json:"hours,omitempty"`
}

type RoleRank struct {
	RoleID string  `json:"role_id"`
	Title  string  `json:"title"`
	Score  float64 `json:"score"`
	Rank   int     `json:"rank"`
}

const quizNote = "Это быстрая самооценка по нескольким рабочим ситуациям, а не диагноз: правильных ответов нет, " +
	"а балл мини-теста не выше 85 из 100. Результат внешнего теста, если он появится, имеет приоритет там, где он выше."

// quizTurn обрабатывает ход беседы, пока идёт мини-тест (или студент попросил его начать).
func (s *Service) quizTurn(ctx context.Context, cs *domain.ChatSession, userMsg *domain.ChatMessage, cat *matching.Catalog,
	p *domain.StudentProfile, skills map[string]float64, as []domain.Assessment, text string, em Emitter) (*TurnResult, error) {

	var (
		reply   string
		view    *softskills.QuestionView
		result  *QuizResultView
		via     string
		changes []string
	)
	q := cs.State.Quiz
	switch {
	case q == nil:
		q = s.newQuiz(cat, p, skills, cs.ID)
		cs.State.Quiz = q
		v := quizView(q)
		view = &v
		intro := "Давай! Это " + fmt.Sprint(len(q.Questions)) + " коротких ситуаций из учёбы и работы, минут на пять. " +
			"Правильных ответов нет — выбирай то, как ты обычно поступаешь на самом деле. Отвечай буквой или своими словами; " +
			"«пропустить» — пропустить ситуацию, «стоп» — закончить."
		hadMini, hadOther := false, false
		for _, a := range as {
			if a.Kind == "soft_skills" {
				if a.Source == quizSource {
					hadMini = true
				} else {
					hadOther = true
				}
			}
		}
		switch {
		case hadMini:
			intro += " Новый результат заменит прежний результат мини-теста."
		case hadOther:
			intro += " Результаты другого теста у тебя уже есть — мини-тест их дополнит."
		}
		reply = intro + "\n\n" + v.Text()
	case wantsQuiz(text):
		v := quizView(q)
		view = &v
		reply = "Тест уже идёт — продолжим с того места, где остановились.\n\n" + v.Text()
	default:
		cur := quizView(q)
		intent, key := softskills.ParseAnswer(text)
		via = "letter"
		if intent == softskills.IntentUnknown {
			key, via = s.classifyQuizAnswer(ctx, cur, text, cs.UserID)
			if key != "" {
				intent = softskills.IntentOption
			}
		}
		var orig string
		if intent == softskills.IntentOption {
			o, ok := softskills.Original(q.Orders[q.Index], key)
			if !ok {
				intent = softskills.IntentUnknown
			}
			orig = o
		}
		switch intent {
		case softskills.IntentStop:
			if answered(q) >= 4 {
				result, changes = s.finishQuiz(ctx, cs, cat, p, as)
				reply = "Хорошо, закончим здесь. " + quizResultText(result)
			} else {
				cs.State.Quiz = nil
				reply = "Хорошо, остановимся — это совсем не обязательно. Если захочешь вернуться, напиши «давай тест». О чём поговорим дальше?"
			}
		case softskills.IntentUnknown:
			q.Unclear++
			if q.Unclear < 2 {
				view = &cur
				reply = "Не получилось сопоставить ответ с вариантами. Какой из них ближе всего — A, B, C или D? " +
					"Можно и своими словами, но чуть подробнее.\n\n" + cur.Text()
				break
			}
			q.Answers = append(q.Answers, domain.QuizAnswer{Question: q.Questions[q.Index], Via: "skip"})
			reply, view, result, changes = s.advanceQuiz(ctx, cs, cat, p, as, "Похоже, эта ситуация не про тебя — пропустим её.")
		case softskills.IntentSkip:
			q.Answers = append(q.Answers, domain.QuizAnswer{Question: q.Questions[q.Index], Via: "skip"})
			reply, view, result, changes = s.advanceQuiz(ctx, cs, cat, p, as, "Пропускаем.")
		case softskills.IntentOption:
			q.Answers = append(q.Answers, domain.QuizAnswer{Question: q.Questions[q.Index], Option: orig, Via: via})
			ack := quizAcks[q.Index%len(quizAcks)]
			if via == "llm" || via == "similarity" {
				ack = "Понятно, это ближе всего к варианту " + key + "."
			}
			reply, view, result, changes = s.advanceQuiz(ctx, cs, cat, p, as, ack)
		}
	}

	for _, w := range strings.SplitAfter(reply, " ") {
		_ = em.Delta(w)
	}
	meta := map[string]any{"kind": "quiz"}
	if via != "" {
		meta["answer_via"] = via
	}
	asst := &domain.ChatMessage{SessionID: cs.ID, Role: "assistant", Content: reply, Meta: meta}
	if err := s.store.AddMessage(ctx, asst); err != nil {
		return nil, err
	}
	em.Event("assistant_message", asst)
	if err := s.store.UpdateSession(ctx, cs); err != nil {
		return nil, err
	}
	res := &TurnResult{UserMessage: userMsg, AssistantMessage: asst, ProfileChanges: changes, Completeness: p.Completeness,
		State: cs.State, Safety: "none", CatalogHits: []CatalogHit{}, Quiz: view, QuizResult: result}
	if view != nil {
		res.Suggestions = []string{"Пропустить", "Закончить тест"}
		em.Event("quiz_question", view)
	} else {
		res.Suggestions = []string{"Собери мне траектории", "Какие роли мне подходят?"}
	}
	if result != nil {
		em.Event("quiz_result", result)
		em.Event("profile_update", map[string]any{"changes": changes, "completeness": p.Completeness, "missing": p.Missing})
	}
	em.Event("state", map[string]any{"state": cs.State, "suggestions": res.Suggestions})
	return res, nil
}

var quizAcks = []string{"Принято.", "Записано.", "Хорошо, дальше.", "Отмечено.", "Спасибо, идём дальше."}

func answered(q *domain.QuizState) int {
	n := 0
	for _, a := range q.Answers {
		if a.Option != "" {
			n++
		}
	}
	return n
}

// advanceQuiz переходит к следующему вопросу или подводит итог.
func (s *Service) advanceQuiz(ctx context.Context, cs *domain.ChatSession, cat *matching.Catalog, p *domain.StudentProfile,
	as []domain.Assessment, ack string) (string, *softskills.QuestionView, *QuizResultView, []string) {

	q := cs.State.Quiz
	q.Index++
	q.Unclear = 0
	if q.Index < len(q.Questions) {
		v := quizView(q)
		return ack + "\n\n" + v.Text(), &v, nil, nil
	}
	if answered(q) == 0 {
		cs.State.Quiz = nil
		return ack + " Все ситуации пропущены, так что оценивать пока нечего — и это нормально. Можем вернуться к тесту позже.", nil, nil, nil
	}
	res, changes := s.finishQuiz(ctx, cs, cat, p, as)
	return ack + " Это была последняя ситуация!\n\n" + quizResultText(res), nil, res, changes
}

func (s *Service) newQuiz(cat *matching.Catalog, p *domain.StudentProfile, skills map[string]float64, seed string) *domain.QuizState {
	// приоритет — мягкие навыки, важные для пяти ближайших студенту ролей
	priority := map[string]float64{}
	for i, m := range matching.RankRoles(cat, p, skills) {
		if i == 5 {
			break
		}
		for _, rs := range m.Role.Skills {
			if cat.IsSoft(rs.Skill) {
				priority[rs.Skill] += rs.Weight * (1 - 0.15*float64(i))
			}
		}
	}
	ids := softskills.Select(priority, softskills.DefaultLength)
	return &domain.QuizState{Questions: ids, Orders: softskills.Orders(seed, ids), StartedAt: time.Now()}
}

func quizView(q *domain.QuizState) softskills.QuestionView {
	return softskills.View(softskills.QuestionByID(q.Questions[q.Index]), q.Orders[q.Index], q.Index+1, len(q.Questions))
}

// classifyQuizAnswer сопоставляет ответ своими словами с вариантом: LLM (строгий JSON с перечнем букв),
// а без неё или при сбое — близость офлайн-эмбеддингов. Пустая буква — уверенности нет.
func (s *Service) classifyQuizAnswer(ctx context.Context, v softskills.QuestionView, text, userID string) (string, string) {
	keys := make([]string, 0, len(v.Options)+1)
	for _, o := range v.Options {
		keys = append(keys, o.Key)
	}
	schema := obj(map[string]any{"option": map[string]any{"type": "string", "enum": append(keys, "none")}})
	req := llm.Request{SystemStatic: promptQuizClassify, Purpose: "quiz", Effort: "low", MaxTokens: 400, UserID: userID,
		Messages: []llm.Message{{Role: "user", Content: v.Text() + "\n\nОТВЕТ СТУДЕНТА: " + text}}}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	raw, _, err := s.llm.CompleteJSON(ctx, req, schema)
	if err == nil {
		var out struct {
			Option string `json:"option"`
		}
		if json.Unmarshal(raw, &out) == nil {
			if contains(keys, out.Option) {
				return out.Option, "llm"
			}
			if out.Option == "none" {
				return "", "llm"
			}
		}
	} else if !errors.Is(err, llm.ErrUnsupported) {
		s.log.Warn("quiz answer classification failed, using similarity", "err", err)
	}
	if k := softskills.MatchText(text, v); k != "" {
		return k, "similarity"
	}
	return "", "similarity"
}

// finishQuiz сохраняет результат как тест soft skills и показывает, как изменился подбор ролей.
func (s *Service) finishQuiz(ctx context.Context, cs *domain.ChatSession, cat *matching.Catalog, p *domain.StudentProfile,
	as []domain.Assessment) (*QuizResultView, []string) {

	q := cs.State.Quiz
	answers := make([]softskills.Answer, 0, len(q.Answers))
	skipped := 0
	for _, a := range q.Answers {
		answers = append(answers, softskills.Answer{Question: a.Question, Option: a.Option})
		if a.Option == "" {
			skipped++
		}
	}
	// навык оцениваем, только если его измеряли минимум две ситуации: по одному ответу выводов не делаем
	var scores []softskills.SkillScore
	for _, sc := range softskills.Score(answers) {
		if sc.Answered >= minAnswersPerSkill {
			scores = append(scores, sc)
		}
	}
	if len(scores) == 0 {
		cs.State.Quiz = nil
		cs.State.QuizDone = true
		v := &QuizResultView{Scores: []QuizSkillView{}, Strengths: []QuizSkillView{}, Growth: []QuizGrowthView{},
			Answered: answered(q), Skipped: skipped,
			Note: "Ответов пока слишком мало, чтобы делать выводы о навыках, — результат не сохранён. Тест можно пройти заново: напиши «давай тест»."}
		return v, nil
	}
	beforeSkills := matching.SkillMap(p, as, cat)
	before := matching.RankRoles(cat, p, beforeSkills)

	a := &domain.Assessment{UserID: cs.UserID, Source: quizSource, Kind: "soft_skills", Scores: map[string]float64{},
		ExternalID: "minitest:" + cs.UserID} // повторное прохождение заменяет прежний результат
	for _, sc := range scores {
		a.Scores[sc.Skill] = sc.Score
	}
	view := interpretQuiz(cat, scores)
	view.Answered, view.Skipped = answered(q), skipped
	a.Summary = quizSummary(view)
	cs.State.Quiz = nil
	cs.State.QuizDone = true
	if err := s.store.AddAssessment(ctx, a); err != nil {
		s.log.Error("save mini-test result", "err", err)
		view.Note = "Не удалось сохранить результат — попробуй пройти тест ещё раз чуть позже. " + quizNote
		return view, nil
	}
	view.AssessmentID, view.TakenAt = a.ID, a.TakenAt

	// пересчёт: прежний результат мини-теста заменён новым
	after := make([]domain.Assessment, 0, len(as)+1)
	for _, x := range as {
		if x.Source != quizSource {
			after = append(after, x)
		}
	}
	after = append(after, *a)
	afterRanked := matching.RankRoles(cat, p, matching.SkillMap(p, after, cat))
	view.RolesBefore, view.RolesAfter = topRoles(before, 3), topRoles(afterRanked, 3)
	var changes []string
	if fresh, err := s.mutateProfile(ctx, p.UserID, nil); err == nil {
		*p = *fresh
		changes = append(changes, "добавлены результаты мини-теста soft skills")
	}
	return view, changes
}

func topRoles(ranked []matching.RoleMatch, n int) []RoleRank {
	out := make([]RoleRank, 0, n)
	for i, m := range ranked {
		if i == n {
			break
		}
		out = append(out, RoleRank{RoleID: m.RoleID, Title: m.Title, Score: m.Score, Rank: i + 1})
	}
	return out
}

// interpretQuiz — сильные стороны, зоны роста с советом и курсами каталога, развивающими навык.
func interpretQuiz(cat *matching.Catalog, scores []softskills.SkillScore) *QuizResultView {
	v := &QuizResultView{Scores: []QuizSkillView{}, Strengths: []QuizSkillView{}, Growth: []QuizGrowthView{}, Note: quizNote}
	for _, sc := range scores {
		v.Scores = append(v.Scores, QuizSkillView{Skill: sc.Skill, Name: cat.SkillName(sc.Skill), Score: sc.Score,
			Level: math.Round(sc.Score/20*10) / 10, Answered: sc.Answered})
	}
	for _, sc := range v.Scores {
		if len(v.Strengths) < 3 && sc.Score >= 60 {
			v.Strengths = append(v.Strengths, sc)
		}
	}
	for i := len(v.Scores) - 1; i >= 0 && len(v.Growth) < 2; i-- {
		sc := v.Scores[i]
		if sc.Score >= 55 {
			break
		}
		v.Growth = append(v.Growth, QuizGrowthView{QuizSkillView: sc, Tip: softskills.Tips[sc.Skill], Courses: coursesForSkill(cat, sc.Skill, 2)})
	}
	return v
}

func coursesForSkill(cat *matching.Catalog, skill string, n int) []CatalogRef {
	var list []*domain.Course
	for i := range cat.Courses {
		for _, cs := range cat.Courses[i].Skills {
			if cs.Skill == skill {
				list = append(list, &cat.Courses[i])
				break
			}
		}
	}
	sort.SliceStable(list, func(a, b int) bool { return list[a].DurationHours < list[b].DurationHours })
	out := []CatalogRef{}
	for i, c := range list {
		if i == n {
			break
		}
		out = append(out, CatalogRef{ID: c.ID, Title: c.Title, Hours: c.DurationHours})
	}
	return out
}

func quizSummary(v *QuizResultView) string {
	var st, gr []string
	for _, x := range v.Strengths {
		st = append(st, fmt.Sprintf("%s %.0f", x.Name, x.Score))
	}
	for _, x := range v.Growth {
		gr = append(gr, fmt.Sprintf("%s %.0f", x.Name, x.Score))
	}
	s := fmt.Sprintf("Мини-тест в диалоге: %d ситуаций.", v.Answered)
	if len(st) > 0 {
		s += " Сильные стороны: " + strings.Join(st, ", ") + "."
	}
	if len(gr) > 0 {
		s += " Зоны роста: " + strings.Join(gr, ", ") + "."
	}
	return s
}

// quizResultText — итог для чата.
func quizResultText(v *QuizResultView) string {
	if len(v.Scores) == 0 {
		return v.Note
	}
	var b strings.Builder
	b.WriteString("Вот что получилось по твоим ответам.\n")
	if len(v.Strengths) > 0 {
		b.WriteString("\nСильные стороны:\n")
		for _, x := range v.Strengths {
			fmt.Fprintf(&b, "• %s — %.0f/100\n", x.Name, x.Score)
		}
	} else {
		b.WriteString("\nЯрко выраженных сильных сторон тест не показал — это скорее значит, что ты действуешь по ситуации.\n")
	}
	if len(v.Growth) > 0 {
		b.WriteString("\nЧто можно прокачать:\n")
		for _, x := range v.Growth {
			fmt.Fprintf(&b, "• %s — %.0f/100: %s.", x.Name, x.Score, x.Tip)
			if len(x.Courses) > 0 {
				fmt.Fprintf(&b, " На платформе есть курс «%s» (%d ч).", x.Courses[0].Title, x.Courses[0].Hours)
			}
			b.WriteString("\n")
		}
	}
	if len(v.RolesAfter) > 0 {
		was := map[string]int{}
		for _, r := range v.RolesBefore {
			was[r.RoleID] = r.Rank
		}
		kept := 0
		for _, r := range v.RolesAfter {
			if _, ok := was[r.RoleID]; ok {
				kept++
			}
		}
		var parts []string
		for _, r := range v.RolesAfter {
			part := fmt.Sprintf("«%s» (%d%%)", r.Title, int(r.Score*100))
			// пометки нужны, только если тройка изменилась частично; если целиком — это и так видно
			if kept > 0 {
				if w, ok := was[r.RoleID]; !ok {
					part += " — новая в тройке"
				} else if w > r.Rank {
					part += " — поднялась"
				}
			}
			parts = append(parts, part)
		}
		b.WriteString("\nС учётом теста ближе всего роли: " + strings.Join(parts, ", ") + ".\n")
	}
	b.WriteString("\n" + v.Note + "\n\nКак тебе результат — узнаёшь себя? Можем обсудить его или сразу собрать траектории.")
	return b.String()
}

// ---------- API вне чата ----------

// CancelQuiz прерывает идущий мини-тест в беседе.
func (s *Service) CancelQuiz(ctx context.Context, userID, sessionID string) error {
	unlock, err := s.lockSession(ctx, sessionID)
	if err != nil {
		return err
	}
	defer unlock()
	cs, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if cs.UserID != userID {
		return domain.ErrForbidden
	}
	if cs.State.Quiz == nil {
		return fmt.Errorf("%w: мини-тест в этой беседе не идёт", domain.ErrConflict)
	}
	cs.State.Quiz = nil
	return s.store.UpdateSession(ctx, cs)
}

// StartQuiz начинает мини-тест в беседе (как если бы студент нажал кнопку-подсказку).
func (s *Service) StartQuiz(ctx context.Context, userID, sessionID string, em Emitter) (*TurnResult, error) {
	cs, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if cs.UserID != userID {
		return nil, domain.ErrForbidden
	}
	if cs.Mode != domain.ModeExplore {
		return nil, fmt.Errorf("%w: мини-тест доступен в профориентационной беседе (mode=explore)", domain.ErrConflict)
	}
	return s.SendMessage(ctx, userID, sessionID, QuizStartPhrase, em)
}

// AnswerQuiz — ответ кнопкой (буква показанного варианта).
func (s *Service) AnswerQuiz(ctx context.Context, userID, sessionID, option string, em Emitter) (*TurnResult, error) {
	option = strings.ToUpper(strings.TrimSpace(option))
	if !contains([]string{"A", "B", "C", "D"}, option) {
		return nil, fmt.Errorf("%w: option должен быть A, B, C или D", domain.ErrValidation)
	}
	cs, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if cs.UserID != userID {
		return nil, domain.ErrForbidden
	}
	if cs.State.Quiz == nil {
		return nil, fmt.Errorf("%w: мини-тест в этой беседе не идёт", domain.ErrConflict)
	}
	return s.SendMessage(ctx, userID, sessionID, option, em)
}

// SoftSkillsResult — последний результат мини-теста студента с интерпретацией.
func (s *Service) SoftSkillsResult(ctx context.Context, userID string) (*QuizResultView, error) {
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	as, err := s.store.ListAssessments(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, a := range as { // отсортированы от новых к старым
		if a.Source != quizSource {
			continue
		}
		scores := make([]softskills.SkillScore, 0, len(a.Scores))
		for sk, v := range a.Scores {
			scores = append(scores, softskills.SkillScore{Skill: sk, Score: v})
		}
		sort.Slice(scores, func(i, j int) bool {
			if scores[i].Score != scores[j].Score {
				return scores[i].Score > scores[j].Score
			}
			return scores[i].Skill < scores[j].Skill
		})
		v := interpretQuiz(cat, scores)
		v.AssessmentID, v.TakenAt = a.ID, a.TakenAt
		return v, nil
	}
	return nil, domain.ErrNotFound
}
