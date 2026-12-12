package service

import (
	"strings"
	"testing"

	"github.com/pulse/career-assistant/internal/domain"
)

// Студент говорит одно, потом другое: ассистент принимает последнее сказанное и уточняет.
func TestContradictions(t *testing.T) {
	c := cat()
	p := &domain.StudentProfile{}
	MergeExtraction(p, HeuristicExtract(c, "Учусь на 2 курсе. Люблю цифры и анализ данных, Python знаю хорошо. Хочу стать аналитиком данных. Готов 10 часов в неделю, онлайн"))
	if p.CourseYear != 2 || !has(p.LikedRoles, "r-da") || !has(p.Interests, "анализ данных") || p.WeeklyHours != 10 {
		t.Fatalf("setup profile %+v", p)
	}
	ex := HeuristicExtract(c, "Вообще-то я на 4 курсе. Аналитиком данных быть не хочу, цифры не люблю. Python знаю немного. Времени 2 часа в неделю, лучше очно")
	got := detectContradictions(c, p, ex)
	topics := []string{}
	for _, x := range got {
		topics = append(topics, x.Topic)
	}
	if len(got) != 3 { // не больше трёх за ход
		t.Fatalf("contradictions %v", topics)
	}
	if !strings.Contains(topics[0], "Аналитик данных") || !strings.Contains(topics[1], "анализ данных") || topics[2] != "курс" {
		t.Fatalf("order %v", topics)
	}
	q := clarifyQuestion(got)
	if !strings.Contains(q, "раньше ты говорил") || !strings.HasSuffix(q, "?") {
		t.Fatal(q)
	}
	MergeExtraction(p, ex)
	if p.CourseYear != 4 || has(p.LikedRoles, "r-da") || has(p.Interests, "анализ данных") || p.WeeklyHours != 2 || p.PreferFormat != "offline" {
		t.Fatalf("latest statement must win: %+v", p)
	}
	for _, s := range p.Skills {
		if s.Skill == "python" && s.Level != 1 {
			t.Fatalf("dialog skill level must follow the latest statement: %+v", s)
		}
	}
	// подтверждённый уровень словами не понижается и противоречием не считается
	p.Skills = []domain.SkillLevel{{Skill: "python", Level: 3, Source: VerifiedSource}}
	ex = HeuristicExtract(c, "Python знаю немного")
	if len(detectContradictions(c, p, ex)) != 0 {
		t.Fatal("verified level is not a contradiction")
	}
	MergeExtraction(p, ex)
	if p.Skills[0].Level != 3 {
		t.Fatal("verified level lowered")
	}
	// согласованная реплика — без уточнений
	if got := detectContradictions(c, p, HeuristicExtract(c, "На 4 курсе, 3 часа в неделю")); len(got) != 0 {
		t.Fatalf("no contradiction expected: %+v", got)
	}
}

func TestPendingTopic(t *testing.T) {
	p := &domain.StudentProfile{Missing: []string{"цели на ближайший год", "курс"}}
	st := domain.SessionState{PendingTopic: "цели на ближайший год"}
	if pendingTopic(st, p) != "цели на ближайший год" {
		t.Fatal("pending topic expected")
	}
	st.Returned = []string{"цели на ближайший год"}
	if pendingTopic(st, p) != "" {
		t.Fatal("returns only once")
	}
	st = domain.SessionState{PendingTopic: "курс"}
	p.Missing = []string{"цели на ближайший год"} // ответил — тема закрыта
	if pendingTopic(st, p) != "" {
		t.Fatal("answered topic is closed")
	}
	if !strings.Contains(returnBlock("курс"), "вернись") || returnBlock("") != "" {
		t.Fatal("return block")
	}
	if nextPending("курс", "", "", false) != "курс" || nextPending("", "курс", "Вот курсы.", false) != "" {
		t.Fatal("rules: only the question actually asked")
	}
	if nextPending("", "курс", "На каком ты курсе?", true) != "курс" || nextPending("", "курс", "Хорошо.", true) != "" {
		t.Fatal("llm: focus only when the reply asks")
	}
}

func TestExtractSpecialty(t *testing.T) {
	for in, want := range map[string]string{
		"учусь на экономиста, 3 курс":                   "экономиста",
		"учусь на 3 курсе, на экономическом факультете": "экономический факультет",
		"моя специальность прикладная информатика.":     "прикладная информатика",
		"учусь на 2 курсе":                              "",
		"просто привет":                                 "",
	} {
		if got := extractSpecialty(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestStudyYearIsNotCourseRequest(t *testing.T) {
	for _, s := range []string{"Учусь на 2 курсе", "я студент третьего курса", "Привет, 4-й курс, экономист", "на последнем курсе"} {
		if k := requestedKind(s); k != "" {
			t.Errorf("%q → %q", s, k)
		}
	}
	for _, s := range []string{"Посоветуй курсы по SQL", "какой курс пройти по Python?", "Хочу пройти курс"} {
		if k := requestedKind(s); k != "course" {
			t.Errorf("%q → %q", s, k)
		}
	}
}
