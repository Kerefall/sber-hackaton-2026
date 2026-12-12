package service

import (
	"strings"
	"testing"

	"github.com/pulse/career-assistant/internal/interview"
)

func TestWantsInterview(t *testing.T) {
	for text, want := range map[string]bool{
		"Давай порепетируем собеседование":                  true,
		"Проведи со мной собеседование на аналитика данных": true,
		"Можешь провести собеседование?":                    true,
		"Хочу потренироваться перед интервью":               true,
		"Давай пробное собеседование на тестировщика":       true,
		"Меня пригласили на собеседование":                  false,
		"Не хочу репетировать собеседование":                false,
		"Хочу потренироваться в SQL":                        false,
		"Тренажёр собеседования":                            true,
	} {
		if got := wantsInterview(text); got != want {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
}

func TestWantsInterviewStop(t *testing.T) {
	for text, want := range map[string]bool{
		"стоп": true,
		"Закончить собеседование": true,
		"хватит, устал":           true,
		"В прошлом проекте я решил, что хватит терпеть ручные отчёты, и автоматизировал их на Python": false,
		"Я работал в команде из пяти человек":                                                         false,
	} {
		if got := wantsInterviewStop(text); got != want {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
}

func TestFeedbackText(t *testing.T) {
	txt := feedbackText(interview.Feedback{Score: 2, Verdict: "Слабо.", Strengths: []string{"по делу"}, Improve: []string{"добавьте пример"}}, "Конкретный случай.")
	for _, want := range []string{"Оценка: 2 из 5 — Слабо.", "Получилось: по делу.", "Что добавить: добавьте пример.", "Интервьюер ждёт: Конкретный случай."} {
		if !strings.Contains(txt, want) {
			t.Errorf("нет %q в %q", want, txt)
		}
	}
}

func TestJoinClauses(t *testing.T) {
	if got := joinClauses([]string{"Хороший объём.", " Есть цифры. ", ""}); got != "Хороший объём; Есть цифры" {
		t.Fatalf("%q", got)
	}
}
