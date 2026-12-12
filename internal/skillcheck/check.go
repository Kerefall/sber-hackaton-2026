// Package skillcheck — мини-задачи для подтверждения уровня навыка вместо самооценки.
//
// Попытка: по 2 случайные задачи на каждый из трёх уровней сложности (базовый, уверенный,
// продвинутый), варианты ответов перемешаны. Уровень засчитывается, только если решены обе
// его задачи и все уровни ниже: угадать подтверждённый уровень почти невозможно
// (шанс случайно пройти базовый уровень — 1/16).
package skillcheck

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"
	"sync/atomic"
)

// Question — задача из банка. Answer — индекс верного варианта в Options.
type Question struct {
	ID      string
	Skill   string
	Tier    int // 2 — базовый, 3 — уверенный, 4 — продвинутый
	Topic   string
	Text    string
	Options []string
	Answer  int
	Explain string
}

// Item — задача в конкретной попытке: Perm[i] — индекс варианта банка, показанного на позиции i.
type Item struct {
	QID  string `json:"q"`
	Perm []int  `json:"p"`
}

// QuestionView — задача без ответа, как её видит студент.
type QuestionView struct {
	ID      string   `json:"id"`
	Tier    int      `json:"tier"`
	Level   string   `json:"level"` // базовый | уверенный | продвинутый
	Topic   string   `json:"topic"`
	Text    string   `json:"text"`
	Options []string `json:"options"` // в порядке A, B, C, D
}

const (
	PerTier  = 2 // задач каждого уровня в попытке
	MinTier  = 2
	MaxTier  = 4
	MaxLevel = MaxTier // выше 4 задачами не подтверждается: уровень 5 — реальный опыт
)

// index — банк задач: встроенные плюс одобренные методистом. Меняется целиком (атомарно),
// поэтому попытки, начатые до обновления, проверяются без блокировок.
type index struct {
	byID    map[string]*Question
	bySkill map[string]map[int][]*Question // только задачи, которые можно выдавать
	extra   int
}

var current atomic.Pointer[index]

func init() {
	builtin := allQuestions()
	for i := range builtin {
		q := &builtin[i]
		if q.Answer < 0 || q.Answer >= len(q.Options) || q.Tier < MinTier || q.Tier > MaxTier {
			panic("skillcheck: bad question " + q.ID)
		}
	}
	ix := build(builtin, nil, nil)
	if len(ix.byID) != len(builtin) {
		panic("skillcheck: duplicate question id")
	}
	for skill, tiers := range ix.bySkill {
		for t := MinTier; t <= MaxTier; t++ {
			if len(tiers[t]) < PerTier {
				panic(fmt.Sprintf("skillcheck: %s: на уровень %d нужно не меньше %d задач", skill, t, PerTier))
			}
		}
	}
	current.Store(ix)
}

func build(builtin, extra, retired []Question) *index {
	ix := &index{byID: map[string]*Question{}, bySkill: map[string]map[int][]*Question{}, extra: len(extra)}
	add := func(q *Question, selectable bool) {
		if _, dup := ix.byID[q.ID]; dup {
			return
		}
		ix.byID[q.ID] = q
		if !selectable {
			return
		}
		if ix.bySkill[q.Skill] == nil {
			ix.bySkill[q.Skill] = map[int][]*Question{}
		}
		ix.bySkill[q.Skill][q.Tier] = append(ix.bySkill[q.Skill][q.Tier], q)
	}
	for i := range builtin {
		add(&builtin[i], true)
	}
	for i := range extra {
		add(&extra[i], true)
	}
	// снятые задачи не выдаются, но начатые с ними попытки проверяются
	for i := range retired {
		add(&retired[i], false)
	}
	// навык без полного набора задач на каждый уровень не выдаётся
	for skill, tiers := range ix.bySkill {
		for t := MinTier; t <= MaxTier; t++ {
			if len(tiers[t]) < PerTier {
				delete(ix.bySkill, skill)
				break
			}
		}
	}
	return ix
}

// SetExtra подключает задачи, одобренные методистом (approved), и снятые с выдачи (retired).
// Некорректные задачи пропускаются; возвращает число подключённых.
func SetExtra(approved, retired []Question) int {
	ok := func(in []Question) []Question {
		out := make([]Question, 0, len(in))
		for _, q := range in {
			if len(Validate(q, nil).Errors) == 0 {
				out = append(out, q)
			}
		}
		return out
	}
	a := ok(approved)
	current.Store(build(allQuestions(), a, ok(retired)))
	return len(a)
}

// Count — сколько задач выдаётся по навыку на каждом уровне.
func Count(skill string) map[int]int {
	out := map[int]int{}
	for t, qs := range current.Load().bySkill[skill] {
		out[t] = len(qs)
	}
	return out
}

// Builtin — встроенные задачи навыка (для проверки дублей).
func Builtin(skill string) []Question {
	var out []Question
	for _, q := range allQuestions() {
		if q.Skill == skill {
			out = append(out, q)
		}
	}
	return out
}

// Skills — навыки, для которых есть задачи (по алфавиту).
func Skills() []string {
	ix := current.Load()
	out := make([]string, 0, len(ix.bySkill))
	for s := range ix.bySkill {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// Has сообщает, можно ли подтвердить навык задачами.
func Has(skill string) bool { _, ok := current.Load().bySkill[skill]; return ok }

// Size — сколько задач в одной попытке.
func Size() int { return PerTier * (MaxTier - MinTier + 1) }

// Pick выбирает задачи для новой попытки: по PerTier каждого уровня, от простых к сложным,
// варианты перемешаны.
func Pick(skill string, rnd *rand.Rand) []Item {
	tiers := current.Load().bySkill[skill]
	var out []Item
	for t := MinTier; t <= MaxTier; t++ {
		qs := append([]*Question(nil), tiers[t]...)
		rnd.Shuffle(len(qs), func(i, j int) { qs[i], qs[j] = qs[j], qs[i] })
		for _, q := range qs[:PerTier] {
			out = append(out, Item{QID: q.ID, Perm: rnd.Perm(len(q.Options))})
		}
	}
	return out
}

// View — задачи попытки без ответов.
func View(items []Item) []QuestionView {
	ix := current.Load()
	out := make([]QuestionView, 0, len(items))
	for _, it := range items {
		q := ix.byID[it.QID]
		if q == nil {
			continue
		}
		opts := make([]string, len(it.Perm))
		for pos, idx := range it.Perm {
			opts[pos] = q.Options[idx]
		}
		out = append(out, QuestionView{ID: q.ID, Tier: q.Tier, Level: TierLabel(q.Tier), Topic: q.Topic, Text: q.Text, Options: opts})
	}
	return out
}

// Graded — разбор одной задачи после ответа.
type Graded struct {
	ID      string `json:"id"`
	Tier    int    `json:"tier"`
	Topic   string `json:"topic"`
	Text    string `json:"text"`
	Given   string `json:"given"`   // буква ответа студента ("" — без ответа)
	Correct string `json:"correct"` // буква верного варианта
	Answer  string `json:"answer"`  // текст верного варианта
	OK      bool   `json:"ok"`
	Explain string `json:"explain"`
}

// TierResult — итог по уровню сложности.
type TierResult struct {
	Tier    int    `json:"tier"`
	Level   string `json:"level"`
	Correct int    `json:"correct"`
	Total   int    `json:"total"`
	Passed  bool   `json:"passed"`
}

type Result struct {
	Questions  []Graded     `json:"questions"`
	Tiers      []TierResult `json:"tiers"`
	Correct    int          `json:"correct"`
	Total      int          `json:"total"`
	Level      int          `json:"level"`       // подтверждённый уровень 0..4
	WeakTopics []string     `json:"weak_topics"` // темы задач с ошибками
}

// Grade проверяет ответы. answers: id задачи → буква варианта (A–D) в порядке показа.
func Grade(items []Item, answers map[string]string) Result {
	res := Result{Questions: []Graded{}, WeakTopics: []string{}}
	tiers := map[int]*TierResult{}
	ix := current.Load()
	for _, it := range items {
		q := ix.byID[it.QID]
		if q == nil {
			continue
		}
		pos := -1
		for p, idx := range it.Perm {
			if idx == q.Answer {
				pos = p
			}
		}
		given := normLetter(answers[q.ID])
		g := Graded{ID: q.ID, Tier: q.Tier, Topic: q.Topic, Text: q.Text, Given: given, Correct: letter(pos),
			Answer: q.Options[q.Answer], Explain: q.Explain}
		g.OK = given != "" && given == g.Correct
		res.Questions = append(res.Questions, g)
		tr := tiers[q.Tier]
		if tr == nil {
			tr = &TierResult{Tier: q.Tier, Level: TierLabel(q.Tier)}
			tiers[q.Tier] = tr
		}
		tr.Total++
		res.Total++
		if g.OK {
			tr.Correct++
			res.Correct++
		} else if !containsStr(res.WeakTopics, q.Topic) {
			res.WeakTopics = append(res.WeakTopics, q.Topic)
		}
	}
	// уровень: подряд пройденные уровни сложности снизу; уровень пройден, если решены все его задачи
	res.Level = 0
	if res.Correct > 0 {
		res.Level = 1
	}
	chain := true
	for t := MinTier; t <= MaxTier; t++ {
		tr := tiers[t]
		if tr == nil {
			continue
		}
		tr.Passed = tr.Total > 0 && tr.Correct == tr.Total
		if chain && tr.Passed {
			res.Level = t
		} else {
			chain = false
		}
		res.Tiers = append(res.Tiers, *tr)
	}
	return res
}

func TierLabel(t int) string {
	switch t {
	case 2:
		return "базовый"
	case 3:
		return "уверенный"
	case 4:
		return "продвинутый"
	}
	return ""
}

func letter(pos int) string {
	if pos < 0 || pos > 25 {
		return ""
	}
	return string(rune('A' + pos))
}

// normLetter принимает «a», «B», «в» (кириллица) и «1»…«4».
func normLetter(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	// кириллические «А», «В», «С» визуально совпадают с латинскими; «Б» и «Д» — вторая и четвёртая буквы
	if v, ok := map[string]string{"А": "A", "Б": "B", "В": "B", "С": "C", "Д": "D", "1": "A", "2": "B", "3": "C", "4": "D"}[s]; ok {
		return v
	}
	if len(s) == 1 && s[0] >= 'A' && s[0] <= 'Z' {
		return s
	}
	return ""
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
