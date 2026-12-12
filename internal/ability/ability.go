// Package ability — результаты тестов способностей платформы (логическая и числовая секции).
//
// Партнёр выгружает их в Excel: строка — попытка, человек обозначен обезличенным PersonId.
// Пакет разбирает выгрузку по названиям колонок (их порядок может меняться), а процентиль
// считает по распределению баллов всей выборки партнёра (norms.json — только счётчики баллов,
// без персональных данных; собирается командой cmd/catalogbuild -norms).
package ability

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	Logic   = "logic"
	Numeric = "numeric"
)

// Titles — как тест называется на платформе.
var Titles = map[string]string{
	Logic:   "Тест способностей. Логическая секция",
	Numeric: "Тест способностей. Числовая секция",
}

// Result — одна завершённая попытка.
type Result struct {
	PersonID    string    `json:"person_id"`
	Test        string    `json:"test"` // logic | numeric
	Attempt     int       `json:"attempt"`
	Score       float64   `json:"score"`
	MaxScore    float64   `json:"max_score"`
	Percent     float64   `json:"percent"`
	CompletedAt time.Time `json:"completed_at"`
}

// Report — итог разбора выгрузки.
type Report struct {
	Test       string   `json:"test"`
	Rows       int      `json:"rows"`
	Completed  int      `json:"completed"`
	InProgress int      `json:"skipped_in_progress"`
	Invalid    int      `json:"skipped_invalid"`
	Errors     []string `json:"errors,omitempty"`
}

var ErrFormat = errors.New("не похоже на выгрузку теста способностей")

var columns = map[string]string{
	"название теста":              "test",
	"personid":                    "person",
	"номер попытки":               "attempt",
	"статус попытки":              "status",
	"дата завершения попытки":     "date",
	"набранный балл в попытке":    "score",
	"максимальный балл":           "max",
	"набранный процент в попытке": "percent",
}

func norm(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

// DetectTest определяет секцию по названию теста.
func DetectTest(title string) string {
	t := norm(title)
	switch {
	case strings.Contains(t, "логическ"):
		return Logic
	case strings.Contains(t, "числов"):
		return Numeric
	}
	return ""
}

// Parse разбирает строки листа (первая непустая — заголовок). Учитываются только завершённые
// попытки (статус SUCCESS); незавершённые и битые строки считаются в отчёте, но не импортируются.
func Parse(rows [][]string) ([]Result, Report, error) {
	var rep Report
	h := -1
	idx := map[string]int{}
	for i, r := range rows {
		for j, c := range r {
			if f, ok := columns[norm(c)]; ok {
				idx[f] = j
			}
		}
		if len(idx) > 0 {
			h = i
			break
		}
	}
	for _, need := range []string{"test", "person", "status", "score", "max"} {
		if _, ok := idx[need]; !ok {
			return nil, rep, fmt.Errorf("%w: нет колонки «%s»", ErrFormat, colName(need))
		}
	}
	cell := func(r []string, f string) string {
		j, ok := idx[f]
		if !ok || j >= len(r) {
			return ""
		}
		return strings.TrimSpace(r[j])
	}
	var out []Result
	for i, r := range rows[h+1:] {
		if len(strings.Join(r, "")) == 0 {
			continue
		}
		rep.Rows++
		line := h + i + 2
		test := DetectTest(cell(r, "test"))
		if test == "" {
			rep.Invalid++
			rep.addErr(fmt.Sprintf("строка %d: неизвестный тест %q", line, cell(r, "test")))
			continue
		}
		if rep.Test == "" {
			rep.Test = test
		}
		if !strings.EqualFold(cell(r, "status"), "SUCCESS") {
			rep.InProgress++
			continue
		}
		person := cell(r, "person")
		score, e1 := num(cell(r, "score"))
		maxS, e2 := num(cell(r, "max"))
		if person == "" || person == "-" || e1 != nil || e2 != nil || maxS <= 0 || score < 0 || score > maxS {
			rep.Invalid++
			rep.addErr(fmt.Sprintf("строка %d: нет PersonId или баллы вне диапазона", line))
			continue
		}
		res := Result{PersonID: person, Test: test, Attempt: 1, Score: score, MaxScore: maxS}
		if a, err := strconv.Atoi(cell(r, "attempt")); err == nil && a > 0 {
			res.Attempt = a
		}
		res.Percent = math.Round(score/maxS*1000) / 10
		if t, err := time.Parse("02-01-2006", cell(r, "date")); err == nil {
			res.CompletedAt = t
		}
		out = append(out, res)
		rep.Completed++
	}
	return out, rep, nil
}

func (r *Report) addErr(s string) {
	if len(r.Errors) < 20 {
		r.Errors = append(r.Errors, s)
	}
}

func colName(f string) string {
	for k, v := range columns {
		if v == f {
			return k
		}
	}
	return f
}

func num(s string) (float64, error) {
	return strconv.ParseFloat(strings.Replace(s, ",", ".", 1), 64)
}

// ---------- нормы ----------

//go:embed norms.json
var normsJSON []byte

// Norms — сколько человек в выборке партнёра набрали каждый балл: test → балл → число людей.
type Norms map[string]map[string]int

var norms = func() Norms {
	var n Norms
	if err := json.Unmarshal(normsJSON, &n); err != nil {
		panic("ability: norms.json: " + err.Error())
	}
	return n
}()

// SampleSize — размер выборки, по которой считается процентиль.
func SampleSize(test string) int {
	n := 0
	for _, c := range norms[test] {
		n += c
	}
	return n
}

// Percentile — доля выборки (0..100), набравшей строго меньше; половина набравших столько же
// засчитывается (средний ранг). -1, если норм для теста нет.
func Percentile(test string, score float64) float64 {
	total, below, equal := 0, 0.0, 0.0
	for k, c := range norms[test] {
		v, err := strconv.ParseFloat(k, 64)
		if err != nil {
			continue
		}
		total += c
		switch {
		case v < score:
			below += float64(c)
		case v == score:
			equal += float64(c)
		}
	}
	if total == 0 {
		return -1
	}
	return math.Round((below+equal/2)/float64(total)*100*10) / 10
}

// Band — словесная оценка по процентилю (или по проценту решённого, если норм нет).
func Band(r Result) string {
	p := Percentile(r.Test, r.Score)
	if p < 0 {
		p = r.Percent
	}
	switch {
	case p >= 75:
		return "high"
	case p >= 35:
		return "medium"
	default:
		return "low"
	}
}

// Describe — фраза для профиля и промпта: «Логическая секция: 8 из 10 (80%), выше, чем у 70% прошедших».
func Describe(r Result) string {
	name := map[string]string{Logic: "Логическая секция", Numeric: "Числовая секция"}[r.Test]
	s := fmt.Sprintf("%s: %s из %s (%s%%)", name, trim(r.Score), trim(r.MaxScore), trim(r.Percent))
	if p := Percentile(r.Test, r.Score); p >= 0 {
		s += fmt.Sprintf(", выше, чем у %d%% прошедших", int(math.Round(p)))
	}
	return s
}

func trim(f float64) string {
	return strconv.FormatFloat(math.Round(f*10)/10, 'f', -1, 64)
}

// Latest оставляет по каждому тесту последнюю завершённую попытку.
func Latest(rs []Result) map[string]Result {
	out := map[string]Result{}
	for _, r := range rs {
		if cur, ok := out[r.Test]; !ok || r.Attempt > cur.Attempt || (r.Attempt == cur.Attempt && r.CompletedAt.After(cur.CompletedAt)) {
			out[r.Test] = r
		}
	}
	return out
}

// Demand — какие секции важны для направления роли. Числовая — для работы с цифрами,
// логическая — для анализа, разработки и безопасности.
func Demand(area string) []string {
	switch area {
	case "data", "finance":
		return []string{Numeric, Logic}
	case "it", "security", "business", "engineering", "legal", "management":
		return []string{Logic}
	}
	return nil
}
