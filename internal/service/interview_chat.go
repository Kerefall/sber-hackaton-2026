package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/interview"
	"github.com/pulse/career-assistant/internal/matching"
	"github.com/pulse/career-assistant/internal/metrics"
)

// InterviewChatView — собеседование тренажёра в чате: текущий вопрос, разбор прошлого ответа или итог.
type InterviewChatView struct {
	ID        string              `json:"id"`
	RoleTitle string              `json:"role_title"`
	Question  *InterviewQuestion  `json:"question,omitempty"`
	Total     int                 `json:"total"`
	Feedback  *interview.Feedback `json:"feedback,omitempty"`
	Summary   *InterviewSummary   `json:"summary,omitempty"`
}

var interviewTriggers = []string{"порепетир", "репетиц", "потренир", "тренировк", "тренажер", "проведи ", "провести ",
	"проведем ", "проведешь ", "устрой ", "устроим ", "мок-интервью",
	"mock interview", "пробное собеседование", "пробное интервью", "сыграй интервьюера", "побудь интервьюером",
	"будь интервьюером", "имитацию собеседования", "имитация собеседования"}

// wantsInterview — просьба порепетировать собеседование: «давай порепетируем собеседование на аналитика».
func wantsInterview(text string) bool {
	t := strings.ToLower(strings.ReplaceAll(text, "ё", "е"))
	if !containsAny(t, []string{"собеседовани", "интервью", "тренажер"}) || !containsAny(t, interviewTriggers) {
		return false
	}
	return !isNegative(t)
}

var interviewStop = []string{"стоп", "хватит", "закончим", "закончить", "заверши", "прервать", "прерви", "выйти", "выход", "надоело"}

func wantsInterviewStop(text string) bool {
	t := strings.TrimSpace(matching.NormalizeText(text))
	if len([]rune(t)) > 40 {
		return false // длинный текст — это ответ, даже если в нём есть «хватит»
	}
	for _, w := range strings.Fields(t) {
		for _, s := range interviewStop {
			if strings.HasPrefix(w, s) {
				return true
			}
		}
	}
	return false
}

func interviewRoleFromText(cat *matching.Catalog, text string) string {
	t := strings.ToLower(text)
	for _, r := range cat.Roles {
		if roleMentioned(t, r.Title) {
			return r.ID
		}
	}
	return ""
}

func questionText(q *InterviewQuestion, total int) string {
	return fmt.Sprintf("**Вопрос %d из %d.** %s", q.N, total, q.Text)
}

func feedbackText(fb interview.Feedback, hint string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Оценка: %d из 5 — %s.", fb.Score, strings.TrimSuffix(fb.Verdict, "."))
	if len(fb.Strengths) > 0 {
		b.WriteString(" Получилось: " + joinClauses(fb.Strengths) + ".")
	}
	if len(fb.Improve) > 0 {
		b.WriteString(" Что добавить: " + joinClauses(fb.Improve) + ".")
	}
	if fb.Score <= 3 && hint != "" {
		b.WriteString(" Интервьюер ждёт: " + strings.TrimSuffix(hint, ".") + ".")
	}
	return strings.ReplaceAll(b.String(), "..", ".")
}

func summaryText(sum *InterviewSummary) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**Итог: %.1f из 5.** %s", sum.Score, sum.Verdict)
	if len(sum.Focus) > 0 {
		b.WriteString("\n\nНад чем поработать: " + joinClauses(sum.Focus) + ".")
	}
	if len(sum.Courses) > 0 {
		var cs []string
		for _, c := range sum.Courses {
			cs = append(cs, "«"+c.Title+"»")
		}
		b.WriteString("\n\nКурсы платформы по слабым местам: " + strings.Join(cs, ", ") + ".")
	}
	if sum.NextStep != "" {
		b.WriteString("\n\n" + sum.NextStep)
	}
	return strings.ReplaceAll(b.String(), "..", ".")
}

// interviewTurn ведёт тренировочное собеседование в беседе: старт, ответы с разбором, итог или выход по «стоп».
func (s *Service) interviewTurn(ctx context.Context, cs *domain.ChatSession, userMsg *domain.ChatMessage, cat *matching.Catalog,
	p *domain.StudentProfile, text string, em Emitter) (*TurnResult, error) {

	var reply string
	var view *InterviewChatView
	st := cs.State.Interview
	switch {
	case st == nil:
		v, err := s.StartInterview(ctx, cs.UserID, interviewRoleFromText(cat, text))
		switch {
		case errors.Is(err, domain.ErrRateLimited):
			reply = "Сегодня вы уже прошли все тренировочные собеседования — давайте продолжим завтра. А пока можно разобрать вопросы, которые вызвали трудности."
		case err != nil:
			return nil, err
		default:
			cs.State.Interview = &domain.InterviewChatState{ID: v.ID, RoleTitle: v.RoleTitle}
			view = &InterviewChatView{ID: v.ID, RoleTitle: v.RoleTitle, Question: v.Next, Total: len(v.Questions)}
			reply = fmt.Sprintf("Давайте! Я интервьюер, позиция — «%s». Будет %d вопросов: знакомство, мотивация, два профессиональных и два "+
				"о вашем опыте. Отвечайте так, как сказали бы вслух; после каждого ответа — короткий разбор, в конце — итог. "+
				"Напишите «стоп», чтобы закончить.\n\n%s", v.RoleTitle, len(v.Questions), questionText(v.Next, len(v.Questions)))
		}
	case wantsInterviewStop(text):
		cs.State.Interview = nil
		reply = "Хорошо, закончим. Ответы сохранены в тренажёре. Захотите ещё — напишите «давай порепетируем собеседование». О чём поговорим дальше?"
	case wantsInterview(text):
		v, err := s.GetInterview(ctx, cs.UserID, st.ID)
		if err != nil || v.Next == nil {
			cs.State.Interview = nil
			return s.interviewTurn(ctx, cs, userMsg, cat, p, text, em)
		}
		view = &InterviewChatView{ID: v.ID, RoleTitle: v.RoleTitle, Question: v.Next, Total: len(v.Questions)}
		reply = "Собеседование уже идёт — продолжим.\n\n" + questionText(v.Next, len(v.Questions))
	default:
		v, err := s.GetInterview(ctx, cs.UserID, st.ID)
		if err != nil || v.Next == nil {
			// собеседование завершили в другом окне или удалили — начинаем обычный разговор
			cs.State.Interview = nil
			reply = "Это собеседование уже завершено — итог есть в тренажёре. Начать новое? Напишите «давай порепетируем собеседование»."
			break
		}
		res, err := s.answerInterview(ctx, cs.UserID, st.ID, v.Next.N, text, false)
		if errors.Is(err, domain.ErrValidation) {
			view = &InterviewChatView{ID: v.ID, RoleTitle: v.RoleTitle, Question: v.Next, Total: len(v.Questions)}
			reply = fmt.Sprintf("Ответ слишком длинный — уложитесь в %d символов, как в живом разговоре.\n\n%s", interviewMaxAnswer, questionText(v.Next, len(v.Questions)))
			break
		}
		if err != nil {
			return nil, err
		}
		fb := res.Feedback
		view = &InterviewChatView{ID: v.ID, RoleTitle: v.RoleTitle, Total: res.Total, Feedback: &fb, Question: res.Next, Summary: res.Summary}
		reply = feedbackText(fb, res.Hint)
		if res.Summary != nil {
			cs.State.Interview = nil
			reply += "\n\nЭто был последний вопрос.\n\n" + summaryText(res.Summary)
		} else if res.Next != nil {
			reply += "\n\n" + questionText(res.Next, res.Total)
		}
	}

	metrics.ChatTurns.Inc("interview", "rules")
	for _, w := range strings.SplitAfter(reply, " ") {
		_ = em.Delta(w)
	}
	asst := &domain.ChatMessage{SessionID: cs.ID, Role: "assistant", Content: reply, Meta: map[string]any{"kind": "interview"}}
	if err := s.store.AddMessage(ctx, asst); err != nil {
		return nil, err
	}
	em.Event("assistant_message", asst)
	if err := s.store.UpdateSession(ctx, cs); err != nil {
		return nil, err
	}
	res := &TurnResult{UserMessage: userMsg, AssistantMessage: asst, Completeness: p.Completeness, State: cs.State,
		Safety: "none", CatalogHits: []CatalogHit{}, Interview: view, ProfileChanges: []string{}}
	switch {
	case cs.State.Interview != nil:
		res.Suggestions = []string{"Закончить собеседование"}
		em.Event("interview_question", view)
	case view != nil && view.Summary != nil:
		res.Suggestions = []string{"Давай порепетируем собеседование ещё раз", "Собери мне траектории"}
		em.Event("interview_result", view)
	default:
		res.Suggestions = []string{"Собери мне траектории", "Какие роли мне подходят?"}
	}
	em.Event("state", map[string]any{"state": cs.State, "suggestions": res.Suggestions})
	return res, nil
}

// joinClauses склеивает фразы через «; », убирая их собственные точки в конце.
func joinClauses(xs []string) string {
	out := make([]string, 0, len(xs))
	for _, x := range xs {
		if x = strings.TrimRight(strings.TrimSpace(x), ".;"); x != "" {
			out = append(out, x)
		}
	}
	return strings.Join(out, "; ")
}
