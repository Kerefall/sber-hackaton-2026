package matching

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/pulse/career-assistant/internal/domain"
)

// Личная опора обоснования: фраза из рассказа студента (о себе, цели, опыт), ближе всего связанная с ролью.
// Без LLM это самый честный способ показать, что план вырос из его слов, а не из шаблона.

var (
	reClause  = regexp.MustCompile(`[.!?;\n]+|,\s+(?:но|а|и|потому что|поэтому)\s+|,\s+|\s+—\s+`)
	reLetters = regexp.MustCompile(`[\p{L}]+`)
)

// personalStop — частые слова, которые не говорят ничего о роли.
var personalStop = map[string]bool{
	"меня": true, "мне": true, "мной": true, "очень": true, "хочу": true, "хотел": true, "хотела": true, "нравится": true,
	"нравятся": true, "люблю": true, "интересно": true, "интересны": true, "интересна": true, "много": true, "весь": true,
	"всего": true, "день": true, "когда": true, "чтобы": true, "который": true, "которые": true, "этого": true, "этом": true,
	"есть": true, "было": true, "была": true, "буду": true, "быть": true, "тоже": true, "также": true, "сейчас": true,
	"друзей": true, "друзья": true, "своих": true, "свои": true, "свой": true, "работа": true, "работу": true, "работать": true,
	"работе": true, "сидеть": true, "делать": true, "просто": true, "можно": true, "нужно": true, "почему": true,
	"одни": true, "другие": true, "немного": true, "часто": true, "иногда": true, "больше": true, "лучше": true,
}

func personalWords(s string) []string {
	var out []string
	for _, w := range reLetters.FindAllString(strings.ToLower(strings.ReplaceAll(s, "ё", "е")), -1) {
		if utf8.RuneCountInString(w) >= 4 && !personalStop[w] {
			out = append(out, w)
		}
	}
	return out
}

// sameStem — грубое сравнение русских словоформ: общий префикс не короче max(3, min(5, len-1)).
func sameStem(a, b string) bool {
	ra, rb := []rune(a), []rune(b)
	short := len(ra)
	if len(rb) < short {
		short = len(rb)
	}
	need := short - 1
	if need > 5 {
		need = 5
	}
	if need < 3 {
		need = 3
	}
	n := 0
	for n < len(ra) && n < len(rb) && ra[n] == rb[n] {
		n++
	}
	return n >= need
}

// activitySkills — что студент делает, по основе глагола или существительного, и какие навыки это тренирует.
// Нужен для ролей, где слов из рассказа нет, но умение переносится: «придумываю игры» → креативность в SMM.
var activitySkills = []struct {
	stems  []string
	skills []string
}{
	{[]string{"придум", "сочиня", "изобрет", "выдум"}, []string{"creativity"}},
	{[]string{"разбир", "разбор", "анализир", "почему"}, []string{"critical_thinking"}},
	{[]string{"лома", "взлам", "тестир", "ищу ошиб"}, []string{"testing", "critical_thinking"}},
	{[]string{"организ", "староста", "руковож", "возглав"}, []string{"leadership", "time_management"}},
	{[]string{"договар", "перегов"}, []string{"negotiation", "communication"}},
	{[]string{"общаюсь", "знакомл", "объясня"}, []string{"communication"}},
	{[]string{"выступа", "презент"}, []string{"presentation"}},
	{[]string{"пишу", "писать", "текст", "блог", "посты"}, []string{"copywriting"}},
	{[]string{"рисую", "рисова", "иллюстр"}, []string{"graphic_design"}},
	{[]string{"монтир", "снимаю", "видео"}, []string{"video_editing"}},
	{[]string{"помога", "поддерж", "волонт"}, []string{"empathy"}},
	{[]string{"команд"}, []string{"teamwork"}},
	{[]string{"довожу", "доводить", "планир"}, []string{"time_management"}},
	{[]string{"настраива", "собираю", "чиню"}, []string{"attention_to_detail"}},
}

// hasNegation — фраза о том, чего студент не хочет: её нельзя приводить как довод за роль.
func hasNegation(clause string) bool {
	for _, w := range reLetters.FindAllString(strings.ToLower(clause), -1) {
		if w == "не" || w == "нет" || w == "ни" || w == "без" || w == "надоело" || w == "устал" || w == "устала" {
			return true
		}
	}
	return false
}

// PersonalHook возвращает фразу студента, лучше всего связанную с ролью, или "". Если слова роли в рассказе
// не встречаются, но рассказанное занятие тренирует навык роли, возвращает фразу и название этого навыка.
func PersonalHook(cat *Catalog, r *domain.JobRole, p *domain.StudentProfile) (hook, viaSkill string) {
	if r == nil || p == nil {
		return "", ""
	}
	roleText := []string{r.Title, r.Area, r.Description, r.DayInLife, strings.Join(r.Tags, " ")}
	for _, rs := range r.Skills {
		if cat != nil {
			roleText = append(roleText, cat.SkillName(rs.Skill))
		}
		roleText = append(roleText, strings.ReplaceAll(rs.Skill, "_", " "))
	}
	roleWords := personalWords(strings.Join(roleText, " "))

	var sources []string
	for _, s := range append([]string{p.About, p.Goals}, p.Experience...) {
		sources = append(sources, reClause.Split(s, -1)...)
	}
	best, bestScore := "", 0
	for _, clause := range sources {
		clause = strings.TrimSpace(clause)
		n := utf8.RuneCountInString(clause)
		if n < 12 || n > 160 || hasNegation(clause) {
			continue
		}
		score := 0
		for _, w := range personalWords(clause) {
			for _, rw := range roleWords {
				if sameStem(w, rw) {
					score++
					break
				}
			}
		}
		if score > bestScore {
			best, bestScore = clause, score
		}
	}
	if bestScore > 0 {
		return lowerFirstWord(best), ""
	}
	roleSkills := map[string]bool{}
	for _, rs := range r.Skills {
		roleSkills[rs.Skill] = true
	}
	for _, clause := range sources {
		clause = strings.TrimSpace(clause)
		if n := utf8.RuneCountInString(clause); n < 12 || n > 160 || hasNegation(clause) {
			continue
		}
		low := strings.ToLower(strings.ReplaceAll(clause, "ё", "е"))
		for _, a := range activitySkills {
			for _, st := range a.stems {
				if !strings.Contains(low, st) {
					continue
				}
				for _, sk := range a.skills {
					if roleSkills[sk] {
						name := sk
						if cat != nil {
							name = cat.SkillName(sk)
						}
						return lowerFirstWord(clause), strings.ToLower(name)
					}
				}
			}
		}
	}
	return "", ""
}

// lowerFirstWord делает строчной первую букву, если это не аббревиатура («CTF», «SQL»).
func lowerFirstWord(s string) string {
	r := []rune(s)
	if len(r) > 1 && r[1] >= 'a' && r[1] <= 'я' || len(r) > 1 && strings.ToLower(string(r[1])) == string(r[1]) {
		return strings.ToLower(string(r[:1])) + string(r[1:])
	}
	return s
}
