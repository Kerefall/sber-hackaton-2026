package service

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/llm"
	"github.com/pulse/career-assistant/internal/metrics"
	"github.com/pulse/career-assistant/internal/storage"
)

// A/B-проверка промптов. Эксперимент относится к одной задаче (chat, roleplay, plan) и состоит
// из 2–4 вариантов: первый — контрольный (обычно без добавок), остальные добавляют инструкции
// в конец системного промпта. Студент попадает в вариант по хешу id — всегда в один и тот же,
// так что разговор не «прыгает» между стилями. Каждый ответ или траектория запоминают вариант;
// итоги сравнивают оценки студентов, продолжение беседы и принятие траекторий.

var experimentPurposes = map[string]string{
	"chat":     "ответы ассистента в профориентационной беседе",
	"roleplay": "ответы в симуляции рабочего дня",
	"plan":     "тексты персональных траекторий",
}

var reExpID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,62}$`)

type expCache struct {
	mu      sync.Mutex
	at      time.Time
	running map[string]*storage.Experiment // purpose → эксперимент
}

func (s *Service) runningExperiments(ctx context.Context) map[string]*storage.Experiment {
	s.exps.mu.Lock()
	defer s.exps.mu.Unlock()
	if s.exps.running != nil && (s.store == nil || time.Since(s.exps.at) < 30*time.Second) {
		return s.exps.running
	}
	if s.store == nil {
		return map[string]*storage.Experiment{}
	}
	list, err := s.store.ListExperiments(ctx, "running")
	if err != nil {
		s.log.Warn("experiments: load failed", "err", err)
		if s.exps.running != nil {
			return s.exps.running
		}
		return map[string]*storage.Experiment{}
	}
	m := map[string]*storage.Experiment{}
	for i := range list {
		m[list[i].Purpose] = &list[i]
	}
	s.exps.running, s.exps.at = m, time.Now()
	return m
}

func (s *Service) dropExperimentCache() {
	s.exps.mu.Lock()
	s.exps.running = nil
	s.exps.mu.Unlock()
}

// assignVariant — детерминированно: один студент всегда получает один вариант эксперимента.
func assignVariant(e *storage.Experiment, userID string) *storage.ExperimentVariant {
	total := 0.0
	for _, v := range e.Variants {
		total += v.Weight
	}
	if total <= 0 || len(e.Variants) == 0 {
		return nil
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(e.ID + ":" + userID))
	x := float64(h.Sum64()%1_000_000) / 1_000_000 * total
	for i := range e.Variants {
		x -= e.Variants[i].Weight
		if x < 0 {
			return &e.Variants[i]
		}
	}
	return &e.Variants[len(e.Variants)-1]
}

// ExperimentArm — назначенный вариант (nil, если для задачи эксперимент не идёт).
type ExperimentArm struct {
	ExperimentID string
	Variant      string
}

// applyExperiment добавляет инструкции варианта к запросу и возвращает назначенный вариант.
func (s *Service) applyExperiment(ctx context.Context, purpose, userID string, req *llm.Request) *ExperimentArm {
	if userID == "" {
		return nil
	}
	e := s.runningExperiments(ctx)[purpose]
	if e == nil {
		return nil
	}
	v := assignVariant(e, userID)
	if v == nil {
		return nil
	}
	if v.Instructions != "" {
		req.SystemStatic += "\n\nДОПОЛНИТЕЛЬНЫЕ ТРЕБОВАНИЯ К ОТВЕТУ:\n" + v.Instructions
	}
	return &ExperimentArm{ExperimentID: e.ID, Variant: v.Key}
}

func (s *Service) recordExposure(ctx context.Context, arm *ExperimentArm, userID, refKind string, refIDs []string, byLLM bool) {
	if arm == nil || len(refIDs) == 0 {
		return
	}
	if err := s.store.AddExposures(ctx, arm.ExperimentID, arm.Variant, userID, refKind, refIDs, byLLM); err != nil {
		s.log.Warn("experiments: exposure not saved", "err", err, "experiment", arm.ExperimentID)
		return
	}
	metrics.ExperimentExposures.Add(float64(len(refIDs)), arm.ExperimentID, arm.Variant)
}

// ---------- управление ----------

type ExperimentInput struct {
	ID          string                      `json:"id"`
	Purpose     string                      `json:"purpose"`
	Description string                      `json:"description"`
	Variants    []storage.ExperimentVariant `json:"variants"`
}

func (s *Service) CreateExperiment(ctx context.Context, by string, in ExperimentInput) (*storage.Experiment, error) {
	in.ID = strings.TrimSpace(in.ID)
	if !reExpID.MatchString(in.ID) {
		return nil, fmt.Errorf("%w: id — латиница в нижнем регистре, цифры, «-» и «_», 2–63 символа", domain.ErrValidation)
	}
	if _, ok := experimentPurposes[in.Purpose]; !ok {
		return nil, fmt.Errorf("%w: purpose — chat, roleplay или plan", domain.ErrValidation)
	}
	if len(in.Variants) < 2 || len(in.Variants) > 4 {
		return nil, fmt.Errorf("%w: нужно от 2 до 4 вариантов, первый — контрольный", domain.ErrValidation)
	}
	seen := map[string]bool{}
	for i := range in.Variants {
		v := &in.Variants[i]
		v.Key = strings.TrimSpace(v.Key)
		v.Instructions = strings.TrimSpace(v.Instructions)
		if !reExpID.MatchString(v.Key) || seen[v.Key] {
			return nil, fmt.Errorf("%w: ключ варианта %q — уникальный, латиница и цифры", domain.ErrValidation, v.Key)
		}
		seen[v.Key] = true
		if v.Weight == 0 {
			v.Weight = 1
		}
		if v.Weight < 0 || v.Weight > 100 {
			return nil, fmt.Errorf("%w: вес варианта — от 0 до 100", domain.ErrValidation)
		}
		if utf8.RuneCountInString(v.Instructions) > 4000 {
			return nil, fmt.Errorf("%w: инструкции варианта — до 4000 символов", domain.ErrValidation)
		}
		if i > 0 && v.Instructions == "" && in.Variants[0].Instructions == "" {
			return nil, fmt.Errorf("%w: вариант %q ничем не отличается от контрольного", domain.ErrValidation, v.Key)
		}
	}
	e := &storage.Experiment{ID: in.ID, Purpose: in.Purpose, Description: strings.TrimSpace(in.Description), Variants: in.Variants}
	if err := s.store.CreateExperiment(ctx, e, by); err != nil {
		return nil, err
	}
	return e, nil
}

func (s *Service) ListExperiments(ctx context.Context) ([]storage.Experiment, error) {
	return s.store.ListExperiments(ctx, "")
}

func (s *Service) StartExperiment(ctx context.Context, id string) (*storage.Experiment, error) {
	e, err := s.store.StartExperiment(ctx, id)
	s.dropExperimentCache()
	return e, err
}

func (s *Service) StopExperiment(ctx context.Context, id, winner string) (*storage.Experiment, error) {
	if winner != "" {
		e, err := s.store.GetExperiment(ctx, id)
		if err != nil {
			return nil, err
		}
		ok := false
		for _, v := range e.Variants {
			ok = ok || v.Key == winner
		}
		if !ok {
			return nil, fmt.Errorf("%w: варианта %q в эксперименте нет", domain.ErrValidation, winner)
		}
	}
	e, err := s.store.StopExperiment(ctx, id, winner)
	s.dropExperimentCache()
	return e, err
}

// ---------- итоги ----------

type Rate struct {
	Value float64 `json:"value"` // доля
	Low   float64 `json:"low"`   // 95% доверительный интервал (Уилсон)
	High  float64 `json:"high"`
	N     int     `json:"n"`
}

type VariantResult struct {
	Key           string   `json:"key"`
	Control       bool     `json:"control"`
	Instructions  string   `json:"instructions"`
	Users         int      `json:"users"`
	Exposures     int      `json:"exposures"`
	LLMShare      float64  `json:"llm_share"` // доля ответов, где модель действительно сработала
	Likes         int      `json:"likes"`
	Dislikes      int      `json:"dislikes"`
	LikeRate      *Rate    `json:"like_rate,omitempty"`
	ContinueRate  *Rate    `json:"continue_rate,omitempty"` // чат: студент продолжил беседу после ответа
	AcceptRate    *Rate    `json:"accept_rate,omitempty"`   // планы: траекторию приняли
	AvgReplyChars int      `json:"avg_reply_chars,omitempty"`
	Primary       *Rate    `json:"primary"`
	Diff          *float64 `json:"diff_vs_control,omitempty"` // разница основной метрики с контролем, п.п.
	PValue        *float64 `json:"p_value,omitempty"`
}

type ExperimentResults struct {
	Experiment *storage.Experiment `json:"experiment"`
	Metric     string              `json:"primary_metric"`
	MetricInfo string              `json:"primary_metric_info"`
	Variants   []VariantResult     `json:"variants"`
	Verdict    string              `json:"verdict"`
	Leader     string              `json:"leader,omitempty"`
	MinSample  int                 `json:"min_sample"`
}

const expMinSample = 30

func (s *Service) ExperimentResults(ctx context.Context, id string) (*ExperimentResults, error) {
	e, err := s.store.GetExperiment(ctx, id)
	if err != nil {
		return nil, err
	}
	stats, err := s.store.ExperimentStats(ctx, id)
	if err != nil {
		return nil, err
	}
	return buildResults(e, stats), nil
}

func buildResults(e *storage.Experiment, stats []storage.VariantStats) *ExperimentResults {
	by := map[string]storage.VariantStats{}
	for _, st := range stats {
		by[st.Variant] = st
	}
	res := &ExperimentResults{Experiment: e, MinSample: expMinSample}
	// основная метрика: оценки студентов, если их достаточно во всех вариантах, иначе поведенческая
	enoughRatings := true
	for _, v := range e.Variants {
		st := by[v.Key]
		if st.Likes+st.Dislikes < expMinSample {
			enoughRatings = false
		}
	}
	switch {
	case enoughRatings:
		res.Metric, res.MetricInfo = "like_rate", "доля положительных оценок среди оценённых ответов"
	case e.Purpose == "plan":
		res.Metric, res.MetricInfo = "accept_rate", "доля траекторий, которые студент принял"
	default:
		res.Metric, res.MetricInfo = "continue_rate", "доля ответов, после которых студент продолжил беседу"
	}
	for i, v := range e.Variants {
		st := by[v.Key]
		vr := VariantResult{Key: v.Key, Control: i == 0, Instructions: v.Instructions, Users: st.Users, Exposures: st.Exposures,
			Likes: st.Likes, Dislikes: st.Dislikes, AvgReplyChars: int(st.AvgChars)}
		if st.Exposures > 0 {
			vr.LLMShare = round2(float64(st.ByLLM) / float64(st.Exposures))
		}
		vr.LikeRate = wilson(st.Likes, st.Likes+st.Dislikes)
		if e.Purpose == "plan" {
			vr.AcceptRate = wilson(st.Accepted, st.Exposures)
		} else {
			vr.ContinueRate = wilson(st.Continued, st.Exposures)
		}
		switch res.Metric {
		case "like_rate":
			vr.Primary = vr.LikeRate
		case "accept_rate":
			vr.Primary = vr.AcceptRate
		default:
			vr.Primary = vr.ContinueRate
		}
		res.Variants = append(res.Variants, vr)
	}
	ctrl := res.Variants[0].Primary
	bestSig, leader := 0.0, ""
	small := ctrl.N < expMinSample
	for i := 1; i < len(res.Variants); i++ {
		v := &res.Variants[i]
		if v.Primary.N < expMinSample {
			small = true
		}
		if ctrl.N == 0 || v.Primary.N == 0 {
			continue
		}
		d := round2((v.Primary.Value - ctrl.Value) * 100)
		p := round4(twoPropP(ctrl, v.Primary))
		v.Diff, v.PValue = &d, &p
		if p < 0.05 && math.Abs(d) > math.Abs(bestSig) {
			bestSig = d
			if d > 0 {
				leader = v.Key
			} else {
				leader = res.Variants[0].Key
			}
		}
	}
	switch {
	case small:
		res.Verdict = fmt.Sprintf("Данных пока мало: для вывода нужно хотя бы %d наблюдений основной метрики в каждом варианте.", expMinSample)
	case leader == "":
		res.Verdict = "Статистически значимой разницы нет (p ≥ 0.05). Можно продолжить сбор данных или оставить контрольный вариант."
	case leader == res.Variants[0].Key:
		res.Verdict = "Контрольный вариант значимо лучше хотя бы одного из новых (p < 0.05) — новые инструкции стоит пересмотреть."
		res.Leader = leader
	default:
		res.Verdict = fmt.Sprintf("Вариант «%s» значимо лучше контрольного: %+.1f п.п. (p < 0.05). Его инструкции можно переносить в основной промпт.", leader, bestSig)
		res.Leader = leader
	}
	return res
}

// wilson — доля успехов с 95% интервалом Уилсона (устойчив на малых выборках).
func wilson(k, n int) *Rate {
	if n == 0 {
		return &Rate{}
	}
	const z = 1.96
	p := float64(k) / float64(n)
	nn := float64(n)
	den := 1 + z*z/nn
	c := (p + z*z/(2*nn)) / den
	h := z * math.Sqrt(p*(1-p)/nn+z*z/(4*nn*nn)) / den
	return &Rate{Value: round4(p), Low: round4(math.Max(0, c-h)), High: round4(math.Min(1, c+h)), N: n}
}

// twoPropP — двусторонний p-value z-теста для разности двух долей.
func twoPropP(a, b *Rate) float64 {
	n1, n2 := float64(a.N), float64(b.N)
	pool := (a.Value*n1 + b.Value*n2) / (n1 + n2)
	se := math.Sqrt(pool * (1 - pool) * (1/n1 + 1/n2))
	if se == 0 {
		if a.Value == b.Value {
			return 1
		}
		return 0
	}
	z := math.Abs(a.Value-b.Value) / se
	return math.Erfc(z / math.Sqrt2)
}

func round4(f float64) float64 { return math.Round(f*10000) / 10000 }

func round2(f float64) float64 { return math.Round(f*100) / 100 }
