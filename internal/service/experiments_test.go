package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/llm"
	"github.com/pulse/career-assistant/internal/storage"
)

func testExp() *storage.Experiment {
	return &storage.Experiment{ID: "short-replies", Purpose: "chat", Status: "running", Variants: []storage.ExperimentVariant{
		{Key: "control", Weight: 1}, {Key: "short", Weight: 1, Instructions: "Отвечай не длиннее трёх предложений."}}}
}

func TestAssignVariantStickyAndBalanced(t *testing.T) {
	e := testExp()
	counts := map[string]int{}
	for i := 0; i < 4000; i++ {
		u := fmt.Sprintf("00000000-0000-0000-0000-%012d", i)
		v := assignVariant(e, u)
		if again := assignVariant(e, u); again.Key != v.Key {
			t.Fatal("студент должен всегда попадать в один вариант")
		}
		counts[v.Key]++
	}
	if math.Abs(float64(counts["control"]-counts["short"])) > 300 {
		t.Fatalf("распределение 50/50 нарушено: %v", counts)
	}
	e.Variants[1].Weight = 3
	counts = map[string]int{}
	for i := 0; i < 4000; i++ {
		counts[assignVariant(e, fmt.Sprintf("u%d", i)).Key]++
	}
	if share := float64(counts["short"]) / 4000; share < 0.7 || share > 0.8 {
		t.Fatalf("вес 1:3 → около 75%%, получили %.2f", share)
	}
}

func TestApplyExperiment(t *testing.T) {
	s := &Service{}
	s.exps.running, s.exps.at = map[string]*storage.Experiment{"chat": testExp()}, time.Now()
	var short, control string
	for i := 0; short == "" || control == ""; i++ {
		u := fmt.Sprintf("user-%d", i)
		if assignVariant(testExp(), u).Key == "short" {
			short = u
		} else {
			control = u
		}
	}
	req := llm.Request{SystemStatic: "BASE"}
	arm := s.applyExperiment(context.Background(), "chat", short, &req)
	if arm == nil || arm.Variant != "short" || !strings.HasSuffix(req.SystemStatic, "Отвечай не длиннее трёх предложений.") || !strings.HasPrefix(req.SystemStatic, "BASE") {
		t.Fatalf("вариант с инструкциями: %+v %q", arm, req.SystemStatic)
	}
	req = llm.Request{SystemStatic: "BASE"}
	if arm := s.applyExperiment(context.Background(), "chat", control, &req); arm == nil || arm.Variant != "control" || req.SystemStatic != "BASE" {
		t.Fatalf("контроль не меняет промпт: %+v %q", arm, req.SystemStatic)
	}
	if arm := s.applyExperiment(context.Background(), "plan", control, &req); arm != nil {
		t.Fatal("для задачи без эксперимента — nil")
	}
}

func TestExperimentValidation(t *testing.T) {
	s := &Service{}
	ok := []storage.ExperimentVariant{{Key: "a"}, {Key: "b", Instructions: "x"}}
	cases := map[string]ExperimentInput{
		"плохой id":        {ID: "Плохой id", Purpose: "chat", Variants: ok},
		"неизвестная цель": {ID: "e1", Purpose: "extract", Variants: ok},
		"один вариант":     {ID: "e1", Purpose: "chat", Variants: ok[:1]},
		"одинаковые":       {ID: "e1", Purpose: "chat", Variants: []storage.ExperimentVariant{{Key: "a"}, {Key: "b"}}},
		"дубль ключа":      {ID: "e1", Purpose: "chat", Variants: []storage.ExperimentVariant{{Key: "a"}, {Key: "a", Instructions: "x"}}},
		"вес":              {ID: "e1", Purpose: "chat", Variants: []storage.ExperimentVariant{{Key: "a"}, {Key: "b", Instructions: "x", Weight: -1}}},
	}
	for name, in := range cases {
		if _, err := s.CreateExperiment(context.Background(), "", in); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: ждали ошибку валидации, got %v", name, err)
		}
	}
}

func TestStatsHelpers(t *testing.T) {
	r := wilson(8, 10)
	if r.Value != 0.8 || r.Low < 0.44 || r.Low > 0.5 || r.High < 0.94 || r.High > 0.97 {
		t.Fatalf("Уилсон 8/10: %+v", r)
	}
	if p := twoPropP(&Rate{Value: 0.5, N: 200}, &Rate{Value: 0.5, N: 200}); p != 1 {
		t.Fatalf("одинаковые доли → p=1, got %v", p)
	}
	if p := twoPropP(&Rate{Value: 0.40, N: 500}, &Rate{Value: 0.55, N: 500}); p > 0.001 {
		t.Fatalf("40%% vs 55%% на 500 → значимо, got %v", p)
	}
	if p := twoPropP(&Rate{Value: 0.40, N: 20}, &Rate{Value: 0.55, N: 20}); p < 0.05 {
		t.Fatalf("на 20 наблюдениях та же разница незначима, got %v", p)
	}
}

func TestBuildResultsVerdicts(t *testing.T) {
	e := testExp()
	few := []storage.VariantStats{{Variant: "control", Exposures: 10, Continued: 5}, {Variant: "short", Exposures: 10, Continued: 9}}
	if r := buildResults(e, few); !strings.Contains(r.Verdict, "мало") || r.Metric != "continue_rate" {
		t.Fatalf("мало данных: %+v", r)
	}
	win := []storage.VariantStats{{Variant: "control", Exposures: 400, Continued: 200}, {Variant: "short", Exposures: 400, Continued: 260}}
	r := buildResults(e, win)
	if r.Leader != "short" || r.Variants[1].Diff == nil || *r.Variants[1].Diff != 15 {
		t.Fatalf("победитель: %+v %+v", r.Verdict, r.Variants[1])
	}
	// когда оценок хватает во всех вариантах, основная метрика — оценки студентов
	rated := []storage.VariantStats{{Variant: "control", Exposures: 400, Continued: 300, Likes: 40, Dislikes: 20},
		{Variant: "short", Exposures: 400, Continued: 300, Likes: 41, Dislikes: 19}}
	r = buildResults(e, rated)
	if r.Metric != "like_rate" || r.Leader != "" || !strings.Contains(r.Verdict, "нет") {
		t.Fatalf("без значимой разницы: %+v", r)
	}
	plan := &storage.Experiment{ID: "p", Purpose: "plan", Variants: e.Variants}
	if r := buildResults(plan, nil); r.Metric != "accept_rate" || r.Variants[0].AcceptRate == nil {
		t.Fatalf("планы: %+v", r)
	}
}
