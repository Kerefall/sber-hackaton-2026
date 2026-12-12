package softskills

import (
	"context"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"regexp"
	"sort"
	"strings"

	"github.com/pulse/career-assistant/internal/semantic"
)

// DefaultLength — сколько ситуаций в мини-тесте (≈5 минут).
const DefaultLength = 8

// MaxScore — потолок балла мини-теста. Это быстрая самооценка по нескольким ситуациям,
// поэтому она не может дать «экспертный» уровень навыка: 85/100 → уровень 4.25 из 5.
const (
	MinScore = 20.0
	MaxScore = 85.0
)

// Measures — навыки, которые вопрос измеряет, с максимально возможным баллом по каждому.
func (q *Question) Measures() map[string]float64 {
	m := map[string]float64{}
	for _, o := range q.Options {
		for s, p := range o.Points {
			m[s] = math.Max(m[s], p)
		}
	}
	for s, p := range m {
		if p < 2 { // навык, который вопрос задевает лишь косвенно, не считаем измеренным
			delete(m, s)
		}
	}
	return m
}

// Select выбирает n вопросов так, чтобы покрыть навыки с наибольшим приоритетом
// (например, важные для ролей, которые сейчас ближе всего студенту), не повторяя один навык слишком часто.
func Select(priority map[string]float64, n int) []string {
	if n <= 0 || n > len(Bank) {
		n = min(DefaultLength, len(Bank))
	}
	covered := map[string]int{}
	used := map[int]bool{}
	var picked []int
	for len(picked) < n {
		best, bestV := -1, -1.0
		for i := range Bank {
			if used[i] {
				continue
			}
			v := 0.0
			for s := range Bank[i].Measures() {
				w := 1 + priority[s]
				v += w / float64(1+covered[s]*covered[s])
			}
			if v > bestV {
				best, bestV = i, v
			}
		}
		if best < 0 {
			break
		}
		used[best] = true
		picked = append(picked, best)
		for s := range Bank[best].Measures() {
			covered[s]++
		}
	}
	sort.Ints(picked) // порядок банка: от учёбы к работе
	out := make([]string, len(picked))
	for i, idx := range picked {
		out[i] = Bank[idx].ID
	}
	return out
}

// Orders — перемешанный порядок вариантов для каждого вопроса (защита от «всегда выбираю A»).
// Детерминирован от seed, чтобы порядок не менялся между ходами диалога.
func Orders(seed string, questions []string) []string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(seed))
	r := rand.New(rand.NewPCG(h.Sum64(), 0x9e3779b97f4a7c15))
	out := make([]string, len(questions))
	for i, id := range questions {
		q := QuestionByID(id)
		keys := make([]string, len(q.Options))
		for j, o := range q.Options {
			keys[j] = o.Key
		}
		r.Shuffle(len(keys), func(a, b int) { keys[a], keys[b] = keys[b], keys[a] })
		out[i] = strings.Join(keys, "")
	}
	return out
}

var displayKeys = []string{"A", "B", "C", "D", "E", "F"}

// QuestionView — вопрос в том виде, как его видит студент (варианты уже перемешаны).
type QuestionView struct {
	Index     int          `json:"index"` // с 1
	Total     int          `json:"total"`
	ID        string       `json:"id"`
	Situation string       `json:"situation"`
	Options   []OptionView `json:"options"`
}

type OptionView struct {
	Key  string `json:"key"`
	Text string `json:"text"`
}

// View показывает вопрос с порядком вариантов order (строка исходных ключей, например "CADB").
func View(q *Question, order string, index, total int) QuestionView {
	v := QuestionView{Index: index, Total: total, ID: q.ID, Situation: q.Situation}
	for i, orig := range strings.Split(order, "") {
		if o := q.option(orig); o != nil {
			v.Options = append(v.Options, OptionView{Key: displayKeys[i], Text: o.Text})
		}
	}
	return v
}

// Original переводит показанную букву в исходный ключ варианта.
func Original(order, shown string) (string, bool) {
	for i, k := range displayKeys {
		if k == shown && i < len(order) {
			return string(order[i]), true
		}
	}
	return "", false
}

func (q *Question) option(key string) *Option {
	for i := range q.Options {
		if q.Options[i].Key == key {
			return &q.Options[i]
		}
	}
	return nil
}

// Text форматирует вопрос для чата.
func (v QuestionView) Text() string {
	var b strings.Builder
	b.WriteString("Ситуация ")
	b.WriteString(itoa(v.Index))
	b.WriteString(" из ")
	b.WriteString(itoa(v.Total))
	b.WriteString(". ")
	b.WriteString(v.Situation)
	b.WriteString("\n")
	for _, o := range v.Options {
		b.WriteString("\n")
		b.WriteString(o.Key)
		b.WriteString(") ")
		b.WriteString(o.Text)
	}
	return b.String()
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var d []byte
	for i > 0 {
		d = append([]byte{byte('0' + i%10)}, d...)
		i /= 10
	}
	return string(d)
}

// ---------- Разбор ответа ----------

type Intent int

const (
	IntentUnknown Intent = iota
	IntentOption         // выбран вариант (Key — показанная буква)
	IntentSkip           // пропустить вопрос
	IntentStop           // закончить тест
)

// Явный выбор: «б», «B.», «3)», «вариант в», «скорее А, потому что…». Одиночная русская буква
// в начале обычной фразы («а мне кажется…», «в команде я…») выбором не считается.
var (
	rePrefixed = regexp.MustCompile(`^(?:вариант|ответ|выбираю|скорее|наверное|пожалуй|думаю|пусть будет)\s*[«"(]?([a-dа-г1-4])(?:[\s).,!:»"]|$)`)
	reBracket  = regexp.MustCompile(`^[«"(]?([a-dа-г1-4])\s*[).:]`)
	reLatin    = regexp.MustCompile(`^([a-d])(?:\s|$)`)
)

var letterMap = map[string]string{
	"a": "A", "b": "B", "c": "C", "d": "D", "1": "A", "2": "B", "3": "C", "4": "D",
	"а": "A", "б": "B", "в": "C", "г": "D", "с": "C", // «с» — кириллица, похожая на латинскую C
}

// ParseAnswer распознаёт явный выбор буквы, пропуск или остановку теста.
func ParseAnswer(text string) (Intent, string) {
	t := strings.ToLower(strings.TrimSpace(text))
	if t == "" {
		return IntentUnknown, ""
	}
	bare := strings.Trim(t, " \t«»\"'()[].,!?:;")
	if k, ok := letterMap[bare]; ok {
		return IntentOption, k
	}
	for _, re := range []*regexp.Regexp{rePrefixed, reBracket, reLatin} {
		if m := re.FindStringSubmatch(t); m != nil {
			if k, ok := letterMap[m[1]]; ok {
				return IntentOption, k
			}
		}
	}
	// команды распознаём только в коротких репликах, чтобы «…а дальше предложу компромисс» не стало пропуском
	words := len(strings.Fields(t))
	switch {
	case words <= 6 && containsAny(t, "стоп", "хватит", "закончим", "закончить", "выйти из теста", "отмена", "прекрати", "не хочу проходить", "надоело"):
		return IntentStop, ""
	case words <= 4 && containsAny(t, "пропуст", "дальше", "следующ", "не знаю", "сложно выбрать", "затрудняюсь"):
		return IntentSkip, ""
	}
	return IntentUnknown, ""
}

func containsAny(s string, subs ...string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}

// MatchText сопоставляет ответ своими словами с вариантами без LLM: близость офлайн-эмбеддингов
// (словоформы, триграммы, темы). Возвращает показанную букву или "", если уверенности нет.
func MatchText(answer string, v QuestionView) string {
	if len(v.Options) == 0 || len([]rune(strings.TrimSpace(answer))) < 4 {
		return ""
	}
	emb := semantic.NewLocal(512)
	texts := []string{answer}
	for _, o := range v.Options {
		texts = append(texts, o.Text)
	}
	vecs, _ := emb.Embed(context.Background(), texts, semantic.Query)
	best, second, bestKey := -1.0, -1.0, ""
	for i, o := range v.Options {
		c := semantic.Cosine(vecs[0], vecs[i+1])
		if c > best {
			second, best, bestKey = best, c, o.Key
		} else if c > second {
			second = c
		}
	}
	if best < 0.22 || best-second < 0.06 {
		return ""
	}
	return bestKey
}

// ---------- Подсчёт ----------

type Answer struct {
	Question string // id вопроса
	Option   string // исходный ключ варианта; пусто — пропущен
}

type SkillScore struct {
	Skill    string  `json:"skill"`
	Score    float64 `json:"score"`    // 0..100 (на деле MinScore..MaxScore)
	Answered int     `json:"answered"` // сколько ситуаций измеряли навык
}

// Score переводит ответы в баллы навыков: доля набранного от максимально возможного
// по отвеченным вопросам, измеряющим навык, в шкале MinScore..MaxScore.
func Score(answers []Answer) []SkillScore {
	got, maxP := map[string]float64{}, map[string]float64{}
	cnt := map[string]int{}
	for _, a := range answers {
		q := QuestionByID(a.Question)
		if q == nil || a.Option == "" {
			continue
		}
		o := q.option(a.Option)
		if o == nil {
			continue
		}
		for s, mx := range q.Measures() {
			maxP[s] += mx
			got[s] += math.Min(o.Points[s], mx)
			cnt[s]++
		}
	}
	out := make([]SkillScore, 0, len(maxP))
	for s, mx := range maxP {
		ratio := got[s] / mx
		out = append(out, SkillScore{Skill: s, Score: math.Round(MinScore + (MaxScore-MinScore)*ratio), Answered: cnt[s]})
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Score != out[b].Score {
			return out[a].Score > out[b].Score
		}
		return out[a].Skill < out[b].Skill
	})
	return out
}
