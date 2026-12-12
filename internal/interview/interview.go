// Package interview — тренажёр собеседования: подбор вопросов под роль и разбор ответов правилами.
// Разбор не зависит от LLM: модель, если она подключена, только дополняет его (см. service).
package interview

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

type Kind string

const (
	KindIntro      Kind = "intro"
	KindMotivation Kind = "motivation"
	KindBehavioral Kind = "behavioral"
	KindSkill      Kind = "skill"
)

// Question — вопрос банка. Text и Hint могут содержать %s (роль или навык).
type Question struct {
	ID       string   `json:"id"`
	Kind     Kind     `json:"kind"`
	Skill    string   `json:"skill,omitempty"` // профессиональный навык (для KindSkill)
	Soft     string   `json:"soft,omitempty"`  // soft skill, который проверяет поведенческий вопрос
	Text     string   `json:"text"`
	Hint     string   `json:"hint"`
	Keywords []string `json:"keywords,omitempty"`
	STAR     bool     `json:"star,omitempty"` // ждём рассказ о случае: ситуация → действия → результат
}

// Planned — вопрос конкретного собеседования (с подставленной ролью или навыком).
type Planned struct {
	Question
	N int `json:"n"` // номер с 1
}

// RoleInput — то, что нужно знать о роли для подбора вопросов.
type RoleInput struct {
	Title      string
	TitleIn    string            // «аналитиком данных» — для подстановки в вопросы о мотивации
	HardSkills []string          // профессиональные навыки роли по убыванию важности
	SoftSkills []string          // soft skills роли
	SkillNames map[string]string // id → название
}

// Plan подбирает 6 вопросов: знакомство, мотивация, два по навыкам роли, два поведенческих.
func Plan(r RoleInput, rnd *rand.Rand) []Planned {
	var out []Planned
	add := func(q Question) { out = append(out, Planned{Question: q, N: len(out) + 1}) }

	add(introQuestions[rnd.IntN(len(introQuestions))])
	m := motivationQuestions[rnd.IntN(len(motivationQuestions))]
	m.Text = fmt.Sprintf(m.Text, r.TitleIn)
	add(m)

	// навыки: по одному вопросу на два самых важных профессиональных навыка роли
	used := map[string]bool{}
	for _, sk := range r.HardSkills {
		if countKind(out, KindSkill) == 2 {
			break
		}
		if q, ok := skillQuestion(sk, r.SkillNames[sk], rnd, used); ok {
			add(q)
		}
	}
	for countKind(out, KindSkill) < 2 { // у роли мало навыков — общие вопросы о навыке
		q := genericSkill[countKind(out, KindSkill)%len(genericSkill)]
		name := "основной навык профессии"
		if len(r.HardSkills) > 0 {
			name = nameOr(r.SkillNames, r.HardSkills[0])
		}
		q.Text = fmt.Sprintf(q.Text, name)
		add(q)
	}

	// поведенческие: сначала про soft skills, которые нужны роли
	beh := append([]Question(nil), behavioralQuestions...)
	rnd.Shuffle(len(beh), func(i, j int) { beh[i], beh[j] = beh[j], beh[i] })
	need := map[string]bool{}
	for _, s := range r.SoftSkills {
		need[s] = true
	}
	sort.SliceStable(beh, func(i, j int) bool { return need[beh[i].Soft] && !need[beh[j].Soft] })
	for _, q := range beh[:2] {
		add(q)
	}
	return out
}

func countKind(ps []Planned, k Kind) int {
	n := 0
	for _, p := range ps {
		if p.Kind == k {
			n++
		}
	}
	return n
}

func nameOr(names map[string]string, id string) string {
	if n := names[id]; n != "" {
		return n
	}
	return id
}

func skillQuestion(skill, name string, rnd *rand.Rand, used map[string]bool) (Question, bool) {
	if used[skill] {
		return Question{}, false
	}
	var cands []Question
	for _, q := range skillQuestions {
		if q.Skill == skill {
			cands = append(cands, q)
		}
	}
	used[skill] = true
	if len(cands) > 0 {
		return cands[rnd.IntN(len(cands))], true
	}
	q := genericSkill[0]
	q.ID = q.ID + "-" + skill
	q.Skill = skill
	if name == "" {
		name = skill
	}
	q.Text = fmt.Sprintf(q.Text, name)
	return q, true
}

// ---------- разбор ответа ----------

// Feedback — разбор одного ответа.
type Feedback struct {
	Score     int      `json:"score"` // 1..5
	Verdict   string   `json:"verdict"`
	Strengths []string `json:"strengths"`
	Improve   []string `json:"improve"`
	Covered   []string `json:"covered,omitempty"` // какие ключевые понятия затронуты
	Missing   []string `json:"missing,omitempty"`
	Words     int      `json:"words"`
	Source    string   `json:"source"` // rules | llm
}

var (
	reWord      = regexp.MustCompile(`[\p{L}\p{N}]+`)
	reNumber    = regexp.MustCompile(`\d`)
	reIAction   = regexp.MustCompile(`(?i)(^|[^\p{L}])я\s+(?:\p{L}+\s+)?\p{L}+(?:л|ла|ли|лся|лась)([^\p{L}]|$)`)
	situationRe = []string{"когда", "однажды", "был случай", "в проекте", "на проекте", "на стажировк", "на работ", "в команд", "на курс", "в универ", "на практик", "в прошлом", "как-то", "в школ", "на хакатон", "в кружк", "в клуб"}
	resultRe    = []string{"в итоге", "в результате", "получилось", "удалось", "итог", "успел", "сдали", "сдал", "выросл", "сократил", "увеличил", "уменьшил", "понял", "научил", "теперь", "вывод"}
	fillers     = []string{"ну", "как бы", "типа", "короче", "в общем", "блин", "чисто"}
	weRe        = regexp.MustCompile(`(?i)(^|[^\p{L}])мы([^\p{L}]|$)`)
)

func norm(s string) string { return strings.ReplaceAll(strings.ToLower(s), "ё", "е") }

// Grade разбирает ответ правилами.
func Grade(q Question, answer string) Feedback {
	a := strings.TrimSpace(answer)
	t := norm(a)
	words := len(reWord.FindAllString(a, -1))
	fb := Feedback{Words: words, Source: "rules", Strengths: []string{}, Improve: []string{}}
	score := 3.0

	switch {
	case words < 12:
		score -= 1.5
		fb.Improve = append(fb.Improve, "Ответ слишком короткий: на собеседовании ждут 4–8 предложений с примером.")
	case words < 30:
		score -= 0.5
		fb.Improve = append(fb.Improve, "Раскройте ответ подробнее: добавьте пример из учёбы, проекта или работы.")
	case words > 300:
		score -= 0.5
		fb.Improve = append(fb.Improve, "Ответ получился длинным: оставьте главное, чтобы уложиться в 1–2 минуты.")
	default:
		fb.Strengths = append(fb.Strengths, "Хороший объём: ответ укладывается в 1–2 минуты.")
	}

	if reNumber.MatchString(a) {
		score += 0.5
		fb.Strengths = append(fb.Strengths, "Есть конкретика в цифрах — это убедительно.")
	} else if words >= 12 && q.Kind != KindIntro {
		fb.Improve = append(fb.Improve, "Добавьте конкретики: цифры, сроки, масштаб (сколько людей, данных, дней).")
	}

	if q.STAR && words >= 12 {
		sit, act, res := containsAny(t, situationRe), reIAction.MatchString(a), containsAny(t, resultRe)
		switch n := b2i(sit) + b2i(act) + b2i(res); {
		case n == 3:
			score += 1
			fb.Strengths = append(fb.Strengths, "Рассказ построен по схеме «ситуация — действия — результат».")
		default:
			score -= 0.5 * float64(3-n)
			var miss []string
			if !sit {
				miss = append(miss, "в какой ситуации это было")
			}
			if !act {
				miss = append(miss, "что именно сделали вы сами («я предложил…», «я написал…»)")
			}
			if !res {
				miss = append(miss, "чем всё закончилось и какой вывод вы сделали")
			}
			fb.Improve = append(fb.Improve, "Расскажите по схеме STAR: не хватает — "+strings.Join(miss, "; ")+".")
		}
		if weRe.MatchString(a) && !reIAction.MatchString(a) {
			fb.Improve = append(fb.Improve, "Звучит «мы», но не видно вашего вклада — интервьюеру важно, что сделали лично вы.")
		}
	}

	if len(q.Keywords) > 0 && words >= 5 {
		for _, k := range q.Keywords {
			if strings.Contains(t, k) {
				fb.Covered = append(fb.Covered, k)
			} else {
				fb.Missing = append(fb.Missing, k)
			}
		}
		ratio := float64(len(fb.Covered)) / float64(len(q.Keywords))
		switch {
		case ratio >= 0.5:
			score += 1
			fb.Strengths = append(fb.Strengths, "Затронуты ключевые понятия темы.")
		case ratio >= 0.25:
			score += 0.25
		default:
			score -= 0.75
			fb.Improve = append(fb.Improve, "Не хватает сути: "+q.Hint)
		}
	}

	if n := countFillers(t); n >= 3 {
		score -= 0.5
		fb.Improve = append(fb.Improve, "Много слов-паразитов («ну», «типа», «как бы») — на собеседовании они снижают впечатление.")
	}
	if words > 0 && strings.Count(a, "!") >= 3 {
		fb.Improve = append(fb.Improve, "Меньше восклицательных знаков — деловой тон звучит увереннее.")
	}
	if isNegativeAboutOthers(t) {
		score -= 0.5
		fb.Improve = append(fb.Improve, "Избегайте обвинений в адрес других — говорите о своих действиях и выводах.")
	}

	fb.Score = clamp(int(score+0.5), 1, 5)
	if words < 3 {
		fb.Score = 1
	}
	fb.Verdict = Verdict(fb.Score)
	if len(fb.Improve) == 0 {
		fb.Improve = append(fb.Improve, "Можно усилить ответ, связав пример с задачами роли.")
	}
	return fb
}

// Verdict — словесная оценка балла.
func Verdict(score int) string {
	switch score {
	case 5:
		return "Сильный ответ"
	case 4:
		return "Хороший ответ, есть что усилить"
	case 3:
		return "Нормально, но интервьюер захочет подробностей"
	case 2:
		return "Слабый ответ — стоит переработать"
	default:
		return "Ответа почти нет"
	}
}

func containsAny(t string, subs []string) bool {
	for _, s := range subs {
		if strings.Contains(t, s) {
			return true
		}
	}
	return false
}

func countFillers(t string) int {
	n := 0
	tokens := strings.FieldsFunc(t, func(r rune) bool { return !unicode.IsLetter(r) && r != '-' })
	joined := " " + strings.Join(tokens, " ") + " "
	for _, f := range fillers {
		n += strings.Count(joined, " "+f+" ")
	}
	return n
}

func isNegativeAboutOthers(t string) bool {
	return containsAny(t, []string{"тупые", "идиот", "дураки", "все виноваты", "они виноваты", "это не моя вина", "ленивые"})
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func clamp(v, lo, hi int) int { return max(lo, min(hi, v)) }

// ---------- итог ----------

// Summary — итог собеседования.
type Summary struct {
	Score      float64  `json:"score"` // средний балл 1..5
	Verdict    string   `json:"verdict"`
	Strongest  []int    `json:"strongest"` // номера вопросов
	Weakest    []int    `json:"weakest"`
	Focus      []string `json:"focus"`       // над чем поработать в первую очередь
	WeakSkills []string `json:"weak_skills"` // навыки, по которым ответы слабые
}

// Summarize подводит итог по разбору всех ответов (fbs[i] — разбор вопроса qs[i]).
func Summarize(qs []Planned, fbs []Feedback) Summary {
	var s Summary
	if len(fbs) == 0 {
		return s
	}
	total := 0
	type ix struct{ n, score int }
	var all []ix
	tips := map[string]int{}
	for i, f := range fbs {
		total += f.Score
		all = append(all, ix{qs[i].N, f.Score})
		for _, t := range f.Improve {
			tips[tipKey(t)]++
		}
		if qs[i].Kind == KindSkill && qs[i].Skill != "" && f.Score <= 2 {
			s.WeakSkills = append(s.WeakSkills, qs[i].Skill)
		}
	}
	s.Score = float64(int(float64(total)/float64(len(fbs))*10+0.5)) / 10
	sort.SliceStable(all, func(i, j int) bool { return all[i].score > all[j].score })
	for _, a := range all {
		if a.score >= 4 && len(s.Strongest) < 2 {
			s.Strongest = append(s.Strongest, a.n)
		}
	}
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].score <= 3 && len(s.Weakest) < 2 {
			s.Weakest = append(s.Weakest, all[i].n)
		}
	}
	type kv struct {
		k string
		n int
	}
	var ranked []kv
	for k, n := range tips {
		ranked = append(ranked, kv{k, n})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].n != ranked[j].n {
			return ranked[i].n > ranked[j].n
		}
		return ranked[i].k < ranked[j].k
	})
	for _, r := range ranked {
		if len(s.Focus) == 3 {
			break
		}
		s.Focus = append(s.Focus, focusText[r.k])
	}
	switch {
	case s.Score >= 4.5:
		s.Verdict = "Вы готовы к собеседованию: ответы убедительные и конкретные."
	case s.Score >= 3.5:
		s.Verdict = "Хороший уровень: доработайте слабые ответы — и можно идти на собеседование."
	case s.Score >= 2.5:
		s.Verdict = "База есть, но ответам не хватает примеров и конкретики. Потренируйтесь ещё раз."
	default:
		s.Verdict = "Пока рано: подготовьте истории из своего опыта и разберите темы роли."
	}
	return s
}

// Подсказки группируются по смыслу, чтобы в итоге не повторять одно и то же.
var focusText = map[string]string{
	"short":    "Отвечайте развёрнуто: 4–8 предложений с примером из своего опыта.",
	"numbers":  "Добавляйте цифры и масштаб: сроки, объёмы, результат в процентах.",
	"star":     "Рассказывайте о случаях по схеме STAR: ситуация, задача, ваши действия, результат.",
	"we":       "Говорите о своём вкладе: «я сделал», а не только «мы сделали».",
	"keywords": "Повторите ключевые темы роли — в ответах на профессиональные вопросы не хватало сути.",
	"long":     "Сокращайте ответы до главного, чтобы укладываться в 1–2 минуты.",
	"fillers":  "Уберите слова-паразиты: потренируйтесь отвечать вслух.",
	"other":    "Связывайте примеры с задачами роли и тем, что вы умеете.",
}

func tipKey(t string) string {
	switch {
	case strings.Contains(t, "короткий") || strings.Contains(t, "подробнее"):
		return "short"
	case strings.Contains(t, "цифры"):
		return "numbers"
	case strings.Contains(t, "STAR"):
		return "star"
	case strings.Contains(t, "«мы»"):
		return "we"
	case strings.Contains(t, "Не хватает сути"):
		return "keywords"
	case strings.Contains(t, "длинным"):
		return "long"
	case strings.Contains(t, "паразит"):
		return "fillers"
	default:
		return "other"
	}
}
