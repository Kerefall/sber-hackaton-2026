package evalplans

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pulse/career-assistant/internal/config"
	"github.com/pulse/career-assistant/internal/llm"
	"github.com/pulse/career-assistant/internal/seed"
	"github.com/pulse/career-assistant/internal/service"
)

// fakeModel — «модель», которая строит траектории по кандидатам из промпта.
// sloppy=true имитирует слабую модель: выдумывает курс, путает недели и пишет по-английски.
type fakeModel struct {
	llm.Provider
	sloppy bool
}

var (
	reRole = regexp.MustCompile(`role_id=([\w-]+)`)
	reRef  = regexp.MustCompile(`(course|event|vacancy) ref_id=([\w-]+)`)
)

func (f fakeModel) Name() string { return "fake" }

func (f fakeModel) CompleteJSON(_ context.Context, req llm.Request, _ map[string]any) (json.RawMessage, llm.Usage, error) {
	blocks := strings.Split(req.SystemDynamic, "\n\n")
	var trajs []map[string]any
	for _, b := range blocks {
		m := reRole.FindStringSubmatch(b)
		if m == nil {
			continue
		}
		var steps []map[string]any
		week := 1
		for _, r := range reRef.FindAllStringSubmatch(b, -1) {
			steps = append(steps, map[string]any{"kind": r[1], "ref_id": r[2], "title": "", "description": "Шаг по плану", "week_from": week, "week_to": week + 3})
			week += 4
		}
		steps = append(steps, map[string]any{"kind": "action", "title": "Мини-проект", "description": "Проект в портфолио", "week_from": week, "week_to": week + 2})
		summary := "Траектория опирается на ваш интерес к цифрам и закономерностям: сначала базовые курсы, затем практика и стажировка."
		if f.sloppy {
			steps = append(steps, map[string]any{"kind": "course", "ref_id": "c-made-up", "week_from": 5, "week_to": 2})
			summary = "This plan is great for you, TODO add details"
		}
		trajs = append(trajs, map[string]any{"role_id": m[1], "kind": "nearest", "title": "План", "summary": summary, "rationale": summary, "steps": steps})
	}
	b, _ := json.Marshal(map[string]any{"trajectories": trajs})
	return b, llm.Usage{}, nil
}

func run(t *testing.T, p llm.Provider, ids ...string) *Summary {
	t.Helper()
	cat, err := seed.OfflineCatalog(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var ps []Persona
	for _, pe := range Personas() {
		for _, id := range ids {
			if pe.ID == id {
				ps = append(ps, pe)
			}
		}
	}
	return Run(context.Background(), service.NewEvalService(p, config.Config{}), cat, ps, 1, nil)
}

func TestRulesBaselineIsClean(t *testing.T) {
	sum := run(t, llm.NewMock(), "economist-numbers", "designer-online", "coder-busy", "data-but-not-analyst", "empty-profile")
	for _, id := range []string{"grounded", "format", "respects_dislikes", "ordered", "realistic_pace", "diverse", "relevant"} {
		if sum.Failures[id] != 0 {
			t.Errorf("правила не должны проваливать %s: %+v", id, sum.Results)
		}
	}
	if _, ok := sum.ByCheck["llm_used"]; ok {
		t.Error("без модели проверки модели не считаются")
	}
}

func TestGoodModelAccepted(t *testing.T) {
	sum := run(t, fakeModel{}, "economist-numbers")
	r := sum.Results[0]
	if r.Source != "llm" || sum.ByCheck["llm_used"] != 1 || sum.ByCheck["raw_grounded"] != 1 || sum.ByCheck["texts"] != 1 {
		t.Fatalf("хорошая модель: %+v", r)
	}
	if sum.ByCheck["personal"] < 0.67 {
		t.Fatalf("обоснование с интересами студента: %+v", r.Checks)
	}
}

func TestSloppyModelCaught(t *testing.T) {
	sum := run(t, fakeModel{sloppy: true}, "economist-numbers")
	failed := map[string]bool{}
	for _, c := range sum.Results[0].Checks {
		if !c.Pass {
			failed[c.ID] = true
		}
	}
	for _, id := range []string{"raw_grounded", "texts"} {
		if !failed[id] {
			t.Errorf("слабая модель должна провалить %s: %+v", id, sum.Results[0].Checks)
		}
	}
	if failed["grounded"] {
		t.Error("платформа отбрасывает выдуманные ссылки — итоговые шаги остаются реальными")
	}
	for _, r := range sum.Results[0].Raw {
		if r.BadRefs == 0 || r.BadWeeks == 0 {
			t.Fatalf("сырые ошибки модели посчитаны: %+v", r)
		}
	}
	good := run(t, fakeModel{}, "economist-numbers")
	if !(good.Score > sum.Score) {
		t.Fatalf("хорошая модель должна получить больше баллов: %v vs %v", good.Score, sum.Score)
	}
	fmt.Printf("хорошая %.3f, слабая %.3f\n", good.Score, sum.Score)
}

func TestSameWord(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"цифры", "цифрам", true}, {"закономерности", "закономерностям", true}, {"продажи", "продажам", true},
		{"интересы", "интерфейсы", false}, {"игры", "игрок", false}, {"Python", "python", true}} {
		if got := sameWord(c.a, c.b); got != c.want {
			t.Errorf("sameWord(%q, %q) = %v", c.a, c.b, got)
		}
	}
}
