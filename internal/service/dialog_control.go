package service

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
)

// Контроль противоречий и возврат к темам — требования кейса к многотемному диалогу.
//
// Противоречие — новая реплика расходится с тем, что студент говорил раньше: роль откликалась,
// а теперь «не моё»; интерес назван и потом отвергнут; курс, формат, время, уровень навыка
// изменились. Ассистент не перезаписывает молча и не спорит: принимает последнее сказанное
// и мягко уточняет, что ближе к правде сейчас.
//
// Возврат к теме — если ассистент о чём-то спросил, а студент ушёл в сторону, после ответа
// на его реплику ассистент один раз возвращается к незакрытому вопросу.

// detectContradictions сравнивает факты новой реплики (правила) с профилем до неё.
func detectContradictions(cat *matching.Catalog, p *domain.StudentProfile, ex Extraction) []domain.Contradiction {
	var out []domain.Contradiction
	add := func(topic, before, now string) {
		if len(out) < 3 {
			out = append(out, domain.Contradiction{Topic: topic, Before: before, Now: now})
		}
	}
	roleTitle := func(id string) string {
		if r := cat.Role(id); r != nil {
			return r.Title
		}
		return id
	}
	for _, id := range ex.DislikedRoles {
		if contains(p.LikedRoles, id) {
			add("роль «"+roleTitle(id)+"»", "она тебе откликалась", "она не подходит")
		}
	}
	for _, id := range ex.LikedRoles {
		if contains(p.DislikedRole, id) {
			add("роль «"+roleTitle(id)+"»", "она тебе не подходила", "она интересна")
		}
	}
	for _, it := range ex.DislikedInterests {
		if contains(p.Interests, it) {
			add("интерес «"+it+"»", "тебе это интересно", "это не интересно")
		}
	}
	if ex.CourseYear > 0 && ex.CourseYear <= 6 && p.CourseYear > 0 && ex.CourseYear != p.CourseYear {
		add("курс", strconv.Itoa(p.CourseYear)+"-й курс", strconv.Itoa(ex.CourseYear)+"-й курс")
	}
	fmtRu := map[string]string{"online": "онлайн", "offline": "очно"}
	if fmtRu[ex.PreferFormat] != "" && fmtRu[p.PreferFormat] != "" && ex.PreferFormat != p.PreferFormat {
		add("формат обучения", fmtRu[p.PreferFormat], fmtRu[ex.PreferFormat])
	}
	if ex.WeeklyHours > 0 && p.WeeklyHours > 0 {
		lo, hi := min(ex.WeeklyHours, p.WeeklyHours), max(ex.WeeklyHours, p.WeeklyHours)
		if float64(hi) >= 2.5*float64(lo) {
			add("время на развитие", fmt.Sprintf("%d ч в неделю", p.WeeklyHours), fmt.Sprintf("%d ч в неделю", ex.WeeklyHours))
		}
	}
	for _, s := range ex.Skills {
		for _, cur := range p.Skills {
			if cur.Skill == s.Skill && cur.Level-s.Level >= 2 && cur.Source != "assessment" && cur.Source != VerifiedSource {
				add("навык «"+cat.SkillName(s.Skill)+"»", "владеешь им уверенно", "знаешь его немного")
			}
		}
	}
	return out
}

// clarifyQuestion — мягкий уточняющий вопрос по первому противоречию.
func clarifyQuestion(c []domain.Contradiction) string {
	if len(c) == 0 {
		return ""
	}
	x := c[0]
	return fmt.Sprintf("Уточню, чтобы ничего не перепутать: раньше ты говорил, что %s, а сейчас — что %s (%s). "+
		"Так бывает, взгляды меняются. Что из этого ближе к тому, что ты думаешь сейчас?", x.Before, x.Now, x.Topic)
}

// contradictionBlock — указание модели в промпте.
func contradictionBlock(c []domain.Contradiction) string {
	if len(c) == 0 {
		return ""
	}
	var parts []string
	for _, x := range c {
		parts = append(parts, fmt.Sprintf("%s: раньше — «%s», сейчас — «%s»", x.Topic, x.Before, x.Now))
	}
	return "ПРОТИВОРЕЧИЯ С ПРЕЖНИМИ ОТВЕТАМИ: " + strings.Join(parts, "; ") +
		". Мягко уточни одно из них одним вопросом, без упрёка и без оценки; профиль уже обновлён по последней реплике.\n"
}

// pendingTopic — незакрытый вопрос, к которому стоит вернуться в этом ходе ("" — не нужно).
func pendingTopic(st domain.SessionState, p *domain.StudentProfile) string {
	t := st.PendingTopic
	if t == "" || contains(st.Returned, t) || !contains(p.Missing, t) {
		return ""
	}
	if _, ok := focusQuestions[t]; !ok {
		return ""
	}
	return t
}

// returnBlock — указание модели вернуться к незакрытой теме.
func returnBlock(topic string) string {
	if topic == "" {
		return ""
	}
	return "НЕЗАКРЫТАЯ ТЕМА: ты спрашивал про «" + topic + "», а студент ответил о другом. Сначала ответь на его реплику, " +
		"затем одним коротким вопросом вернись к этой теме.\n"
}

// nextPending — какую тему считать незакрытой после этого хода: только ту, о которой ассистент
// действительно спросил. Ответ правилами знает свой вопрос (asked); ответ модели — нет, поэтому
// для него берётся тема, которую модель просили узнать (focus), и только если в ответе есть вопрос.
func nextPending(asked, focus, reply string, byLLM bool) string {
	if !byLLM {
		if _, ok := focusQuestions[asked]; ok {
			return asked
		}
		return ""
	}
	if _, ok := focusQuestions[focus]; ok && strings.Contains(reply, "?") {
		return focus
	}
	return ""
}

// specialtyPrefixes — после каких слов студент обычно называет направление обучения.
var specialtyPrefixes = []string{"учусь на ", "учусь по направлению ", "моя специальность ", "специальность ", "направление подготовки "}

// reFacultyChat: «на экономическом факультете» → «экономическ» + окончание.
var reFacultyChat = regexp.MustCompile(`([а-я]+?)(ском|ческом|ном|ом)\s+факультет`)

// extractSpecialty: «учусь на экономиста» → «экономист…», «на экономическом факультете» → «экономический факультет».
func extractSpecialty(t string) string {
	for _, pref := range specialtyPrefixes {
		i := strings.Index(t, pref)
		if i < 0 {
			continue
		}
		rest := t[i+len(pref):]
		if j := strings.IndexAny(rest, ".,;!?\n"); j >= 0 {
			rest = rest[:j]
		}
		words := strings.Fields(rest)
		if len(words) == 0 {
			continue
		}
		if len(words) > 4 {
			words = words[:4]
		}
		// «учусь на 3 курсе» — это курс, а не направление
		if strings.HasPrefix(words[0], "курс") || (len(words) > 1 && strings.HasPrefix(words[1], "курс")) {
			continue
		}
		return strings.Join(words, " ")
	}
	if m := reFacultyChat.FindStringSubmatch(t); m != nil {
		end := map[string]string{"ском": "ский", "ческом": "ческий", "ном": "ный", "ом": "ый"}[m[2]]
		return m[1] + end + " факультет"
	}
	return ""
}

func lowerFirstRune(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToLower(string(r[0])) + string(r[1:])
}
