// Команда eval — офлайн-проверка качества траекторий на фиксированных профилях студентов.
//
//	go run ./cmd/eval                                   # правила без модели (базовая линия)
//	go run ./cmd/eval -provider ollama -base-url http://localhost:11434/v1 -model qwen2.5:7b
//	go run ./cmd/eval -provider anthropic -runs 2 -out eval.json
//
// База не нужна: каталог берётся из демо-данных. Выход с кодом 1, если средний балл ниже -min.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"sort"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/config"
	"github.com/pulse/career-assistant/internal/evalplans"
	"github.com/pulse/career-assistant/internal/llm"
	"github.com/pulse/career-assistant/internal/seed"
	"github.com/pulse/career-assistant/internal/service"
)

func main() {
	cfg := config.Load()
	provider := flag.String("provider", cfg.LLM.Provider, "mock | anthropic | openai | ollama (по умолчанию LLM_PROVIDER)")
	model := flag.String("model", "", "модель (по умолчанию из ANTHROPIC_MODEL / OPENAI_MODEL)")
	baseURL := flag.String("base-url", cfg.LLM.OpenAIBaseURL, "адрес OpenAI-совместимого API, например http://localhost:11434/v1 для Ollama")
	runs := flag.Int("runs", 1, "сколько раз прогнать каждый профиль")
	only := flag.String("persona", "", "только эти профили (через запятую)")
	out := flag.String("out", "", "сохранить подробный отчёт в JSON")
	minScore := flag.Float64("min", 0, "минимальный средний балл 0..1; ниже — код выхода 1")
	timeout := flag.Duration("timeout", 3*time.Minute, "таймаут одного ответа модели")
	list := flag.Bool("list", false, "показать профили и выйти")
	flag.Parse()

	personas := evalplans.Personas()
	if *list {
		for _, p := range personas {
			fmt.Printf("%-22s %s\n", p.ID, p.Description)
		}
		return
	}
	if *only != "" {
		want := map[string]bool{}
		for _, id := range strings.Split(*only, ",") {
			want[strings.TrimSpace(id)] = true
		}
		var sel []evalplans.Persona
		for _, p := range personas {
			if want[p.ID] {
				sel = append(sel, p)
			}
		}
		if len(sel) == 0 {
			fail("нет таких профилей; список: -list")
		}
		personas = sel
	}
	if *runs < 1 {
		*runs = 1
	}

	cfg.LLM.Provider = *provider
	cfg.LLM.OpenAIBaseURL = *baseURL
	cfg.LLM.Timeout = *timeout
	if strings.EqualFold(*provider, "ollama") && cfg.LLM.OpenAIBaseURL == "" {
		cfg.LLM.OpenAIBaseURL = "http://localhost:11434/v1"
	}
	if *model != "" {
		cfg.LLM.AnthropicModel, cfg.LLM.OpenAIModel = *model, *model
	}
	p, err := llm.New(cfg.LLM)
	if err != nil {
		fail(err.Error())
	}
	modelName := map[bool]string{true: cfg.LLM.AnthropicModel, false: cfg.LLM.OpenAIModel}[strings.HasPrefix(strings.ToLower(*provider), "anthropic") || *provider == "claude"]
	if *provider == "mock" || *provider == "" {
		modelName = "— (только правила)"
	}
	cat, err := seed.OfflineCatalog(time.Now())
	if err != nil {
		fail(err.Error())
	}
	svc := service.NewEvalService(&llm.Instrumented{P: p, Timeout: *timeout}, cfg)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	fmt.Printf("Проверка траекторий: провайдер %s, модель %s, профилей %d × %d\n\n", p.Name(), modelName, len(personas), *runs)
	sum := evalplans.Run(ctx, svc, cat, personas, *runs, func(r evalplans.CaseResult) {
		var failed []string
		for _, c := range r.Checks {
			if !c.Pass {
				failed = append(failed, c.ID)
			}
		}
		mark := "✓"
		if len(failed) > 0 {
			mark = "✗ " + strings.Join(failed, ", ")
		}
		fmt.Printf("  %-22s #%d  %5.1f%%  %-5s %6.1fс  %s\n", r.Persona, r.Run, r.Score*100, r.Source, float64(r.LatencyMS)/1000, mark)
	})
	sum.Provider, sum.Model = p.Name(), modelName

	fmt.Printf("\nИтог: %.1f%% (случаев %d, текст модели принят в %.0f%% траекторий, ошибок модели %d, задержка ср. %.1fс / p95 %.1fс)\n",
		sum.Score*100, sum.Cases, sum.LLMShare*100, sum.Errors, float64(sum.AvgLatency)/1000, float64(sum.P95Latency)/1000)
	ids := make([]string, 0, len(sum.ByCheck))
	for id := range sum.ByCheck {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return sum.ByCheck[ids[i]] < sum.ByCheck[ids[j]] })
	fmt.Println("\nПравила (худшие сверху):")
	titles := map[string]string{}
	details := map[string]string{}
	for _, r := range sum.Results {
		for _, c := range r.Checks {
			titles[c.ID] = c.Title
			if !c.Pass && details[c.ID] == "" {
				details[c.ID] = r.Persona + ": " + c.Detail
			}
		}
	}
	for _, id := range ids {
		line := fmt.Sprintf("  %5.1f%%  %-18s %s", sum.ByCheck[id]*100, id, titles[id])
		if d := details[id]; d != "" {
			line += "\n           пример: " + d
		}
		fmt.Println(line)
	}
	if *out != "" {
		b, _ := json.MarshalIndent(sum, "", "  ")
		if err := os.WriteFile(*out, b, 0o644); err != nil {
			fail(err.Error())
		}
		fmt.Println("\nОтчёт:", *out)
	}
	if sum.Score < *minScore {
		fmt.Printf("\nСредний балл %.1f%% ниже порога %.1f%%\n", sum.Score*100, *minScore*100)
		os.Exit(1)
	}
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "eval:", msg)
	os.Exit(2)
}
