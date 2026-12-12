package service

import (
	"context"
	"errors"
	"github.com/pulse/career-assistant/internal/skillcheck"
	"io"
	"log/slog"
	"time"

	"github.com/pulse/career-assistant/internal/config"
	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/llm"
	"github.com/pulse/career-assistant/internal/matching"
)

// Офлайн-оценка траекторий: тот же путь, что в GenerateTrajectories (кандидаты движка → текст модели →
// проверка ссылок и склейка), но без базы. Возвращает и итоговые траектории, и «сырые» ошибки модели,
// которые склейка молча исправляет: ссылки вне каталога, повторы, неверные недели.

// RawPlanStats — что модель выдала до проверки.
type RawPlanStats struct {
	RoleID       string `json:"role_id"`
	Returned     bool   `json:"returned"`      // модель вернула траекторию для этой роли
	Steps        int    `json:"steps"`         // шагов в ответе модели
	BadRefs      int    `json:"bad_refs"`      // ссылки на курсы/мероприятия/вакансии вне выданного списка
	DupRefs      int    `json:"dup_refs"`      // повтор одной ссылки
	BadWeeks     int    `json:"bad_weeks"`     // week_to < week_from, week_from < 1 или больше двух лет
	UnknownKinds int    `json:"unknown_kinds"` // тип шага вне course/event/vacancy/action
	Accepted     bool   `json:"accepted"`      // текст модели прошёл проверку и использован
}

type EvalPlansResult struct {
	Plans      []domain.Trajectory  `json:"plans"`
	Candidates []matching.Candidate `json:"-"`
	Source     string               `json:"source"` // llm | mixed | rules
	Raw        []RawPlanStats       `json:"raw"`
	LLMError   string               `json:"llm_error,omitempty"`
	NoModel    bool                 `json:"no_model"` // провайдер без модели (mock): проверяются только правила
	Latency    time.Duration        `json:"latency"`
}

// NewEvalService — сервис без базы: только генерация траекторий через провайдера.
func NewEvalService(provider llm.Provider, cfg config.Config) *Service {
	return &Service{llm: provider, cfg: cfg, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

// EvalPlans строит траектории для профиля так же, как платформа, и собирает диагностику ответа модели.
func (s *Service) EvalPlans(ctx context.Context, cat *matching.Catalog, p *domain.StudentProfile, skills map[string]float64, as []domain.Assessment, count int) (*EvalPlansResult, error) {
	cands := matching.BuildCandidates(cat, p, skills, count, nil)
	if len(cands) == 0 {
		return nil, errors.New("нет кандидатов")
	}
	res := &EvalPlansResult{Candidates: cands, Source: "rules"}
	plans := make([]domain.Trajectory, len(cands))
	for i, c := range cands {
		plans[i] = matching.RuleBasedPlan(cat, c, p)
	}
	start := time.Now()
	lps, _, err := s.llmPlans(ctx, cat, p, skills, as, cands, nil, "")
	res.Latency = time.Since(start)
	switch {
	case errors.Is(err, llm.ErrUnsupported):
		res.NoModel = true
	case err != nil:
		res.LLMError = err.Error()
	}
	used := 0
	for i, c := range cands {
		st := RawPlanStats{RoleID: c.Pick.RoleID}
		if lp, ok := lps[c.Pick.RoleID]; ok {
			st.Returned = true
			st = rawStats(c, lp, st)
			if merged, ok := mergePlan(cat, c, plans[i], lp); ok {
				matching.AddChecks(cat, c, p, &merged, skillcheck.Has)
				plans[i], st.Accepted = merged, true
				used++
			}
		}
		res.Raw = append(res.Raw, st)
	}
	switch {
	case used == len(plans):
		res.Source = "llm"
	case used > 0:
		res.Source = "mixed"
	}
	for i := range plans {
		s.enrich(cat, &plans[i])
	}
	res.Plans = plans
	return res, nil
}

func rawStats(c matching.Candidate, lp llmTrajectory, st RawPlanStats) RawPlanStats {
	allowed := map[string]string{}
	for _, co := range c.Courses {
		allowed[co.ID] = "course"
	}
	for _, e := range c.Events {
		allowed[e.ID] = "event"
	}
	for _, v := range c.Vacancies {
		allowed[v.ID] = "vacancy"
	}
	seen := map[string]bool{}
	st.Steps = len(lp.Steps)
	for _, x := range lp.Steps {
		if x.WeekFrom < 1 || x.WeekTo < x.WeekFrom || x.WeekTo > 104 {
			st.BadWeeks++
		}
		switch x.Kind {
		case "action":
		case "course", "event", "vacancy":
			if allowed[x.RefID] != x.Kind {
				st.BadRefs++
			} else if seen[x.RefID] {
				st.DupRefs++
			}
			seen[x.RefID] = true
		default:
			st.UnknownKinds++
		}
	}
	return st
}
