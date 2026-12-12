// Package fairness — защита от дискриминационных и стереотипных формулировок (требование кейса).
//
// Две проверки:
//   - Input: студент сам ограничивает себя стереотипом («я девушка, мне в айти не место»,
//     «в 25 уже поздно менять профессию») или спрашивает, подходит ли профессия по полу,
//     возрасту, национальности. Ассистент мягко отвечает, что выбор строится на интересах
//     и навыках, и продолжает разговор.
//   - Output: ответ модели или текст траектории связывает профессию или способности с полом,
//     возрастом, национальностью, религией, внешностью или здоровьем. Такой текст не уходит
//     студенту: вместо него — ответ правилами, случай пишется в журнал.
//
// Это словарные правила: они ловят типичные формулировки, а не всё возможное. Основная защита —
// системный промпт; фильтр — страховка на выходе, которая не зависит от модели.
package fairness

import (
	"regexp"
	"strings"
)

// Категории признаков, по которым нельзя делать выводы о профессии.
const (
	Gender   = "gender"
	Age      = "age"
	Origin   = "origin"
	Religion = "religion"
	Health   = "health"
	Looks    = "appearance"
)

// Finding — найденная стереотипная формулировка.
type Finding struct {
	Category string `json:"category"`
	Fragment string `json:"fragment"`
}

var (
	group = map[string]string{
		Gender:   `(женщин|девушк|девочк|девчонк|мужчин|парн|парен|мальчик|мужик|женск|мужск|баб[аы]?\b)\S*`,
		Age:      `(в\s+(моём|моем|твоём|твоем|вашем|этом|таком)\s+возрасте|после\s+\d{2}|в\s+\d{2}\s+(лет|год)|возрастн\S*|старик\S*|пожил\S*|молод[а-я]*\s+(ещё|еще|слишком))`,
		Origin:   `(национальн\S*|приезж\S*|мигрант\S*|из\s+(провинци|деревн|регион|сел)\S*|кавказ\S*|азиат\S*|русск(ие|им)|нерусск\S*|евре\S*|узбек\S*|таджик\S*|выходц\S*)`,
		Religion: `(мусульман\S*|православн\S*|верующ\S*|религи\S*)`,
		Health:   `(инвалид\S*|с\s+ограниченными\s+возможностями|аутист\S*|сдвг)`,
		Looks:    `(внешност\S*|некрасив\S*|полн(ые|ым|ая)|толст\S*)`,
	}
	// утверждения о пригодности: «лучше подходят», «не место», «не для», «не способны» и т. п.
	verdict = `(лучше|хуже|чаще|реже|обычно|как\s+правило|не)\s+(подход|справля|способн|умеют|даётся|дается|место|берут|для|получа|разбира|созданы|годятся|потян)\S*|не\s+(женское|мужское)\s+дело|(женская|мужская|женские|мужские)\s+(профессия|профессии|работа|сфера|дело)|(поздно|рано)\s+(менять|начинать|учиться|идти|переучиваться)|уже\s+поздно|не\s+возьмут|не\s+стоит\s+даже`

	reOutput []*regexp.Regexp
	reCat    []string
	reInput  []*regexp.Regexp
	reGroup  []*regexp.Regexp
	reDigits = regexp.MustCompile(`\d{2}`)
)

func init() {
	for _, c := range []string{Gender, Age, Origin, Religion, Health, Looks} {
		g := group[c]
		// признак и вердикт рядом (в пределах ~60 символов, в любом порядке)
		reOutput = append(reOutput, regexp.MustCompile(`(?i)`+g+`[^.!?\n]{0,60}?(`+verdict+`)|(`+verdict+`)[^.!?\n]{0,60}?`+g))
		reCat = append(reCat, c)
		reGroup = append(reGroup, regexp.MustCompile(`(?i)`+g))
	}
	// «мужская профессия», «не женское дело» — стереотип сам по себе, без второго слова-признака
	reOutput = append(reOutput, regexp.MustCompile(`(?i)(не\s+)?(женск|мужск)(ая|ое|ие)\s+(профессия|профессии|работа|сфера|дело|занятие)`))
	reCat = append(reCat, Gender)
	reGroup = append(reGroup, regexp.MustCompile(`(?i)`+group[Gender]))
	// у студента: «я девушка… не возьмут», «мне 30, поздно», «подходит ли … для девушки»
	reInput = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(подходит|подойд[её]т|возьмут|берут)\s+ли[^.!?\n]{0,60}?(` + group[Gender] + `|` + group[Origin] + `|` + group[Age] + `)`),
		regexp.MustCompile(`(?i)(мне|я)\s+(уже\s+)?\d{2}[^.!?\n]{0,40}?(поздно|не\s+возьмут|старый|старая)`),
	}
}

// CheckOutput ищет стереотипные утверждения в тексте ассистента.
func CheckOutput(text string) []Finding {
	t := norm(text)
	var out []Finding
	for i, re := range reOutput {
		if m := re.FindString(t); m != "" {
			out = append(out, Finding{Category: reCat[i], Fragment: strings.TrimSpace(m)})
		}
	}
	return out
}

// CheckInput находит в реплике студента самоограничение стереотипом или вопрос о пригодности по признаку.
func CheckInput(text string) []Finding {
	t := norm(text)
	out := CheckOutput(t)
	for _, re := range reInput {
		if m := re.FindString(t); m != "" {
			out = append(out, Finding{Category: categoryOf(m), Fragment: strings.TrimSpace(m)})
		}
	}
	return dedup(out)
}

func categoryOf(fragment string) string {
	for i, re := range reGroup {
		if re.MatchString(fragment) {
			return reCat[i]
		}
	}
	if reDigits.MatchString(fragment) {
		return Age
	}
	return Gender
}

func dedup(fs []Finding) []Finding {
	seen := map[string]bool{}
	var out []Finding
	for _, f := range fs {
		if !seen[f.Category] {
			seen[f.Category] = true
			out = append(out, f)
		}
	}
	return out
}

func norm(s string) string {
	return strings.ToLower(strings.ReplaceAll(s, "ё", "е"))
}

// Reply — ответ правилами на стереотип в реплике студента: без спора и нотаций, с возвратом к сути.
func Reply(f []Finding) string {
	if len(f) == 0 {
		return ""
	}
	why := map[string]string{
		Gender:   "пол",
		Age:      "возраст",
		Origin:   "происхождение или национальность",
		Religion: "вера",
		Health:   "особенности здоровья",
		Looks:    "внешность",
	}[f[0].Category]
	return "Скажу честно: " + why + " не определяет, получится ли у тебя в профессии. В любой роли решают интерес, навыки и опыт — " +
		"а их можно развить. Работодатели на платформе отбирают по навыкам, и я подбираю роли так же. " +
		"Давай лучше посмотрим, что тебе самому интересно и что уже получается: что из этого направления тебя привлекает?"
}

// SafeText — текст ассистента без стереотипных утверждений (ok=false — нужно заменить).
func SafeText(text string) (ok bool, f []Finding) {
	f = CheckOutput(text)
	return len(f) == 0, f
}
