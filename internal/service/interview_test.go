package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/pulse/career-assistant/internal/interview"
	"github.com/pulse/career-assistant/internal/llm"
)

// jsonLLM отвечает заданным JSON (или ошибкой) на CompleteJSON.
type jsonLLM struct {
	llm.Provider
	raw string
	err error
}

func (j jsonLLM) CompleteJSON(context.Context, llm.Request, map[string]any) (json.RawMessage, llm.Usage, error) {
	return json.RawMessage(j.raw), llm.Usage{}, j.err
}

func TestLLMInterviewFeedback(t *testing.T) {
	q := interview.Planned{Question: interview.Question{ID: "x", Kind: interview.KindSkill, Text: "Вопрос", Hint: "Подсказка"}, N: 3}
	rules := interview.Feedback{Score: 3, Source: "rules", Strengths: []string{"правила"}, Improve: []string{"совет правил"}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cases := []struct {
		name   string
		llm    jsonLLM
		score  int
		source string
	}{
		{"модель согласна", jsonLLM{raw: `{"score":4,"strengths":["пример"],"improve":["добавьте цифры"]}`}, 4, "llm"},
		{"модель завышает — не дальше чем на 1 от правил", jsonLLM{raw: `{"score":5,"strengths":[],"improve":["…"]}`}, 4, "llm"},
		{"модель занижает — тоже", jsonLLM{raw: `{"score":1,"strengths":[],"improve":["…"]}`}, 2, "llm"},
		{"оценка вне шкалы", jsonLLM{raw: `{"score":9,"improve":["…"]}`}, 3, "rules"},
		{"без советов", jsonLLM{raw: `{"score":4,"improve":[]}`}, 3, "rules"},
		{"битый JSON", jsonLLM{raw: `{`}, 3, "rules"},
		{"модели нет", jsonLLM{err: llm.ErrUnsupported}, 3, "rules"},
		{"сбой модели", jsonLLM{err: errors.New("timeout")}, 3, "rules"},
	}
	for _, c := range cases {
		s := &Service{llm: c.llm, log: log}
		fb := s.llmInterviewFeedback(context.Background(), q, "ответ", rules, "u")
		if fb.Score != c.score || fb.Source != c.source || fb.Verdict == "" && c.source == "llm" {
			t.Errorf("%s: балл %d (%s), ожидали %d (%s)", c.name, fb.Score, fb.Source, c.score, c.source)
		}
	}
}
