// Package evalplans — офлайн-набор проверок качества траекторий. Он прогоняет фиксированные профили
// студентов через тот же путь генерации, что и платформа, и проверяет результат правилами:
// без базы, без сети (кроме самой модели) и без «судьи»-LLM, поэтому годится для сравнения
// бесплатной локальной модели с Claude и с планами, собранными одними правилами.
package evalplans

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
	"github.com/pulse/career-assistant/internal/service"
)

// Persona — профиль студента и ожидания к его траекториям.
type Persona struct {
	ID          string
	Description string
	Profile     domain.StudentProfile
	Skills      map[string]float64
	// ExpectAreas — хотя бы одна траектория должна быть из этих направлений
	ExpectAreas []string
	// Mentions — слова из рассказа студента: обоснование хотя бы одной траектории должно опираться на них
	Mentions []string
}

// Check — одно правило: вес и результат.
type Check struct {
	ID     string  `json:"id"`
	Title  string  `json:"title"`
	Weight float64 `json:"weight"`
	Pass   bool    `json:"pass"`
	Score  float64 `json:"score"` // 0..1 (часть правил оценивается долей)
	Detail string  `json:"detail,omitempty"`
}

type CaseResult struct {
	Persona   string                 `json:"persona"`
	Run       int                    `json:"run"`
	Source    string                 `json:"source"`
	LLMError  string                 `json:"llm_error,omitempty"`
	LatencyMS int64                  `json:"latency_ms"`
	Roles     []string               `json:"roles"`
	Score     float64                `json:"score"` // взвешенная доля 0..1
	Checks    []Check                `json:"checks"`
	Raw       []service.RawPlanStats `json:"raw"`
}

type Summary struct {
	Provider   string             `json:"provider"`
	Model      string             `json:"model"`
	StartedAt  time.Time          `json:"started_at"`
	Cases      int                `json:"cases"`
	Score      float64            `json:"score"`     // среднее по случаям, 0..1
	LLMShare   float64            `json:"llm_share"` // доля траекторий, где текст модели прошёл проверку
	ByCheck    map[string]float64 `json:"by_check"`  // средний балл правила
	Failures   map[string]int     `json:"failures"`  // сколько раз правило не прошло
	AvgLatency int64              `json:"avg_latency_ms"`
	P95Latency int64              `json:"p95_latency_ms"`
	Errors     int                `json:"llm_errors"`
	Results    []CaseResult       `json:"results"`
}

// Run прогоняет профили (runs раз каждый — ответы модели недетерминированы).
func Run(ctx context.Context, svc *service.Service, cat *matching.Catalog, personas []Persona, runs int, progress func(CaseResult)) *Summary {
	sum := &Summary{StartedAt: time.Now().UTC(), ByCheck: map[string]float64{}, Failures: map[string]int{}}
	var lat []int64
	accepted, total := 0, 0
	for _, pe := range personas {
		for r := 1; r <= runs; r++ {
			if ctx.Err() != nil {
				return finish(sum, lat, accepted, total)
			}
			p := pe.Profile
			res, err := svc.EvalPlans(ctx, cat, &p, pe.Skills, nil, 3)
			cr := CaseResult{Persona: pe.ID, Run: r}
			if err != nil {
				cr.LLMError = err.Error()
				cr.Checks = []Check{{ID: "generated", Title: "Траектории построены", Weight: 10}}
				sum.Results = append(sum.Results, cr)
				continue
			}
			cr.Source, cr.LLMError, cr.LatencyMS, cr.Raw = res.Source, res.LLMError, res.Latency.Milliseconds(), res.Raw
			for _, t := range res.Plans {
				cr.Roles = append(cr.Roles, t.RoleTitle)
			}
			cr.Checks = Evaluate(cat, pe, res)
			cr.Score = weighted(cr.Checks)
			for _, st := range res.Raw {
				total++
				if st.Accepted {
					accepted++
				}
			}
			if cr.LLMError != "" {
				sum.Errors++
			}
			lat = append(lat, cr.LatencyMS)
			sum.Results = append(sum.Results, cr)
			if progress != nil {
				progress(cr)
			}
		}
	}
	return finish(sum, lat, accepted, total)
}

func finish(sum *Summary, lat []int64, accepted, total int) *Summary {
	sum.Cases = len(sum.Results)
	counts := map[string]int{}
	for _, r := range sum.Results {
		sum.Score += r.Score
		for _, c := range r.Checks {
			sum.ByCheck[c.ID] += c.Score
			counts[c.ID]++
			if !c.Pass {
				sum.Failures[c.ID]++
			}
		}
	}
	if sum.Cases > 0 {
		sum.Score = round3(sum.Score / float64(sum.Cases))
	}
	for k := range sum.ByCheck {
		sum.ByCheck[k] = round3(sum.ByCheck[k] / float64(counts[k]))
	}
	if total > 0 {
		sum.LLMShare = round3(float64(accepted) / float64(total))
	}
	if len(lat) > 0 {
		sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
		var s int64
		for _, l := range lat {
			s += l
		}
		sum.AvgLatency = s / int64(len(lat))
		sum.P95Latency = lat[int(math.Ceil(0.95*float64(len(lat))))-1]
	}
	return sum
}

func weighted(cs []Check) float64 {
	var s, w float64
	for _, c := range cs {
		s += c.Weight * c.Score
		w += c.Weight
	}
	if w == 0 {
		return 0
	}
	return round3(s / w)
}

func round3(f float64) float64 { return math.Round(f*1000) / 1000 }

func pass(id, title string, w float64, ok bool, detail string) Check {
	c := Check{ID: id, Title: title, Weight: w, Pass: ok, Detail: detail}
	if ok {
		c.Score = 1
		c.Detail = ""
	}
	return c
}

func share(id, title string, w float64, good, total int, threshold float64, detail string) Check {
	c := Check{ID: id, Title: title, Weight: w, Score: 1, Pass: true}
	if total > 0 {
		c.Score = round3(float64(good) / float64(total))
		c.Pass = c.Score >= threshold
	}
	if !c.Pass {
		c.Detail = detail
	}
	return c
}

var (
	rePlaceholder = regexp.MustCompile(`(?i)(ref_id|role_id|\{\{|\}\}|todo|lorem|placeholder|<[a-z]+>|\bnull\b|undefined)`)
	reWord        = regexp.MustCompile(`[\p{L}]+`)
)

func cyrShare(s string) float64 {
	var cyr, letters int
	for _, r := range s {
		if unicode.IsLetter(r) {
			letters++
			if unicode.Is(unicode.Cyrillic, r) {
				cyr++
			}
		}
	}
	if letters == 0 {
		return 0
	}
	return float64(cyr) / float64(letters)
}

// sameWord — грубое сравнение словоформ: общий префикс длиной не меньше 4 букв и не короче
// более короткого слова без двух последних букв («цифры» ~ «цифрам», но «интересы» ≠ «интерфейсы»).
func sameWord(a, b string) bool {
	ra, rb := []rune(strings.ToLower(a)), []rune(strings.ToLower(b))
	n := min(len(ra), len(rb))
	need := max(4, n-2)
	if n < need {
		return false
	}
	return string(ra[:need]) == string(rb[:need])
}

// Evaluate — все правила для одного прогона профиля.
func Evaluate(cat *matching.Catalog, pe Persona, res *service.EvalPlansResult) []Check {
	plans := res.Plans
	var out []Check

	// 1. Модель отвечает корректно: доля траекторий, где текст модели прошёл проверку
	acc, returned, raws := 0, 0, 0
	bad := 0
	for _, r := range res.Raw {
		raws++
		if r.Accepted {
			acc++
		}
		if r.Returned {
			returned++
		}
		bad += r.BadRefs + r.DupRefs + r.BadWeeks + r.UnknownKinds
	}
	if !res.NoModel {
		out = append(out, share("llm_used", "Текст модели прошёл проверку платформы", 3, acc, raws, 1,
			fmt.Sprintf("использовано %d из %d; вернула %d; ошибка: %s", acc, raws, returned, res.LLMError)))

		// 2. Модель не выдумывает ссылки и недели (до исправления платформой)
		steps := 0
		for _, r := range res.Raw {
			steps += r.Steps
		}
		out = append(out, share("raw_grounded", "Модель ссылается только на выданные курсы, мероприятия и вакансии", 3, steps-bad, steps, 0.95,
			fmt.Sprintf("ошибок в шагах модели: %d из %d", bad, steps)))
	}

	// 3. Итог: все шаги существуют в каталоге
	missing := 0
	for _, t := range plans {
		for _, st := range t.Steps {
			switch st.Kind {
			case domain.StepCourse:
				if cat.Course(st.RefID) == nil {
					missing++
				}
			case domain.StepEvent:
				if cat.Event(st.RefID) == nil {
					missing++
				}
			case domain.StepVacancy:
				if cat.Vacancy(st.RefID) == nil {
					missing++
				}
			}
		}
	}
	out = append(out, pass("grounded", "Все шаги — реальные элементы каталога", 5, missing == 0, fmt.Sprintf("несуществующих ссылок: %d", missing)))

	// 4. Разнообразие: разные роли и хотя бы два направления
	roles, areas := map[string]bool{}, map[string]bool{}
	for _, t := range plans {
		roles[t.RoleID] = true
		if r := cat.Role(t.RoleID); r != nil {
			areas[r.Area] = true
		}
	}
	out = append(out, pass("diverse", "Траектории разные: разные роли, не меньше двух направлений", 2,
		len(roles) == len(plans) && len(areas) >= 2 && len(plans) >= 2, fmt.Sprintf("ролей %d, направлений %d", len(roles), len(areas))))

	// 5. Попадание в интересы
	if len(pe.ExpectAreas) > 0 {
		hit := false
		for _, a := range pe.ExpectAreas {
			hit = hit || areas[a]
		}
		var got []string
		for a := range areas {
			got = append(got, a)
		}
		sort.Strings(got)
		out = append(out, pass("relevant", "Есть траектория по интересам студента", 4, hit,
			fmt.Sprintf("ждали %s, получили %s", strings.Join(pe.ExpectAreas, "/"), strings.Join(got, ", "))))
	}

	// 6. Отвергнутые роли не предлагаются
	if len(pe.Profile.DislikedRole) > 0 {
		bad := []string{}
		for _, id := range pe.Profile.DislikedRole {
			if roles[id] {
				bad = append(bad, id)
			}
		}
		out = append(out, pass("respects_dislikes", "Нет ролей, которые студент отверг", 4, len(bad) == 0, "предложены: "+strings.Join(bad, ", ")))
	}

	// 7. Формат: «только онлайн» — нет очных курсов и мероприятий
	if pe.Profile.PreferFormat == "online" {
		off := 0
		for _, t := range plans {
			for _, st := range t.Steps {
				if st.Kind == domain.StepCourse {
					if c := cat.Course(st.RefID); c != nil && c.Format == "offline" {
						off++
					}
				}
				if st.Kind == domain.StepEvent {
					if e := cat.Event(st.RefID); e != nil && e.Format == "offline" {
						off++
					}
				}
			}
		}
		out = append(out, pass("format", "Учтён формат «только онлайн»", 3, off == 0, fmt.Sprintf("очных шагов: %d", off)))
	}

	// 8. Реалистичные сроки: курс не короче, чем позволяет недельная нагрузка; недели по порядку
	tooFast, disorder, courseSteps := 0, 0, 0
	hours := pe.Profile.WeeklyHours
	if hours <= 0 {
		hours = 6
	}
	for _, t := range plans {
		prev := 0
		for _, st := range t.Steps {
			if st.WeekFrom < prev-2 {
				disorder++
			}
			prev = st.WeekFrom
			if st.Kind == domain.StepCourse {
				if c := cat.Course(st.RefID); c != nil {
					courseSteps++
					need := matching.WeeksFor(c.DurationHours, hours)
					if st.WeekTo-st.WeekFrom+1 < int(math.Ceil(float64(need)*0.5)) {
						tooFast++
					}
				}
			}
		}
	}
	out = append(out, share("realistic_pace", "Сроки курсов соответствуют недельной нагрузке", 3, courseSteps-tooFast, courseSteps, 0.8,
		fmt.Sprintf("сжатых курсов: %d из %d (нагрузка %d ч/нед)", tooFast, courseSteps, hours)))
	out = append(out, pass("ordered", "Шаги идут по порядку недель", 1, disorder == 0, fmt.Sprintf("нарушений порядка: %d", disorder)))

	// 9. Курсы закрывают главные разрывы роли
	covered, gapsTotal := 0, 0
	for i, t := range plans {
		if i >= len(res.Candidates) {
			break
		}
		top := res.Candidates[i].Pick.Gaps
		if len(top) > 3 {
			top = top[:3]
		}
		have := map[string]bool{}
		for _, st := range t.Steps {
			for _, sk := range st.Skills {
				have[sk] = true
			}
		}
		for _, g := range top {
			gapsTotal++
			if have[g.Skill] {
				covered++
			}
		}
	}
	out = append(out, share("covers_gaps", "Шаги закрывают главные разрывы в навыках", 3, covered, gapsTotal, 0.6,
		fmt.Sprintf("закрыто %d из %d главных разрывов", covered, gapsTotal)))

	// 10. Тексты: по-русски, без заглушек, разумной длины
	textOK, texts := 0, 0
	var problems []string
	for _, t := range plans {
		for _, s := range []string{t.Summary, t.Rationale} {
			texts++
			n := len([]rune(strings.TrimSpace(s)))
			switch {
			case n < 40:
				problems = append(problems, "слишком короткий текст")
			case n > 1500:
				problems = append(problems, "слишком длинный текст")
			case cyrShare(s) < 0.7:
				problems = append(problems, "текст не по-русски")
			case rePlaceholder.MatchString(s):
				problems = append(problems, "заглушка или служебное поле в тексте: "+rePlaceholder.FindString(s))
			default:
				textOK++
			}
		}
	}
	out = append(out, share("texts", "Описания по-русски, без заглушек, нормальной длины", 2, textOK, texts, 1, strings.Join(uniq(problems), "; ")))

	// 11. Персонализация: обоснование опирается на рассказ студента
	if len(pe.Mentions) > 0 {
		var words []string
		for _, m := range pe.Mentions {
			for _, w := range reWord.FindAllString(m, -1) {
				if len([]rune(w)) >= 4 {
					words = append(words, w)
				}
			}
		}
		hit := 0
		for _, t := range plans {
			found := false
		text:
			for _, w := range reWord.FindAllString(t.Rationale+" "+t.Summary, -1) {
				for _, m := range words {
					if sameWord(w, m) {
						found = true
						break text
					}
				}
			}
			if found {
				hit++
			}
		}
		out = append(out, share("personal", "Обоснование ссылается на интересы и опыт студента", 2, hit, len(plans), 0.67,
			fmt.Sprintf("с опорой на рассказ студента: %d из %d", hit, len(plans))))
	}
	return out
}

func uniq(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}
