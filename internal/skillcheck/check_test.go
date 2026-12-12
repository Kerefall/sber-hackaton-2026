package skillcheck

import (
	"math/rand/v2"
	"testing"
)

func TestBankIsComplete(t *testing.T) {
	want := []string{"accounting", "backend", "business_analysis", "copywriting", "data_viz", "english", "excel", "figma", "finance_basics",
		"game_design", "git", "graphic_design", "hr_recruiting", "infosec", "javascript", "linux", "marketing_analytics", "ml", "networks",
		"product_management", "project_management", "python", "react", "smm", "sql", "statistics", "teaching", "testing", "ui_design",
		"ux_research", "video_editing"}
	got := Skills()
	if len(got) != len(want) {
		t.Fatalf("навыки %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("навыки %v, ожидали %v", got, want)
		}
	}
	for _, q := range allQuestions() {
		if q.Skill+"-" != q.ID[:len(q.Skill)+1] {
			t.Errorf("%s: id должен начинаться с навыка %s", q.ID, q.Skill)
		}
		if len(q.Options) != 4 || q.Text == "" || q.Explain == "" || q.Topic == "" {
			t.Errorf("%s: нужно 4 варианта, текст, тема и пояснение", q.ID)
		}
		seen := map[string]bool{}
		for _, o := range q.Options {
			if seen[o] {
				t.Errorf("%s: повтор варианта %q", q.ID, o)
			}
			seen[o] = true
		}
	}
}

func TestPickShufflesAndCoversTiers(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	positions := map[string]bool{}
	for n := 0; n < 50; n++ {
		items := Pick("sql", rnd)
		if len(items) != Size() || Size() != 6 {
			t.Fatalf("в попытке %d задач", len(items))
		}
		tiers := map[int]int{}
		seen := map[string]bool{}
		for _, v := range View(items) {
			tiers[v.Tier]++
			if seen[v.ID] {
				t.Fatalf("задача %s повторилась в попытке", v.ID)
			}
			seen[v.ID] = true
		}
		if tiers[2] != 2 || tiers[3] != 2 || tiers[4] != 2 {
			t.Fatalf("по уровням %v", tiers)
		}
		for _, g := range Grade(items, nil).Questions {
			positions[g.Correct] = true
		}
	}
	if len(positions) != 4 {
		t.Fatalf("верный ответ должен оказываться на разных позициях, получили %v", positions)
	}
}

// answersFor отвечает верно на задачи уровней из ok, на остальные — неверно.
func answersFor(items []Item, ok map[int]bool) map[string]string {
	out := map[string]string{}
	for _, g := range Grade(items, nil).Questions {
		if ok[g.Tier] {
			out[g.ID] = g.Correct
		} else if g.Correct == "A" {
			out[g.ID] = "b"
		} else {
			out[g.ID] = "A"
		}
	}
	return out
}

func TestGradeLevels(t *testing.T) {
	items := Pick("python", rand.New(rand.NewPCG(7, 7)))
	cases := []struct {
		ok    map[int]bool
		level int
	}{
		{map[int]bool{}, 0},
		{map[int]bool{2: true}, 2},
		{map[int]bool{2: true, 3: true}, 3},
		{map[int]bool{2: true, 3: true, 4: true}, 4},
		{map[int]bool{3: true, 4: true}, 1}, // без базового уровня сложные не засчитываются
		{map[int]bool{2: true, 4: true}, 2},
	}
	for _, c := range cases {
		r := Grade(items, answersFor(items, c.ok))
		if r.Level != c.level {
			t.Errorf("верно на уровнях %v: уровень %d, ожидали %d", c.ok, r.Level, c.level)
		}
	}
	all := Grade(items, answersFor(items, map[int]bool{2: true, 3: true, 4: true}))
	if all.Correct != 6 || len(all.WeakTopics) != 0 {
		t.Fatalf("всё верно: %d, слабые темы %v", all.Correct, all.WeakTopics)
	}
	// одна ошибка на базовом уровне — уровень 1, тема в слабых
	ans := answersFor(items, map[int]bool{2: true, 3: true, 4: true})
	first := Grade(items, nil).Questions[0]
	ans[first.ID] = ""
	r := Grade(items, ans)
	if r.Level != 1 || len(r.WeakTopics) != 1 || r.WeakTopics[0] != first.Topic {
		t.Fatalf("ошибка в базовой задаче: уровень %d, темы %v", r.Level, r.WeakTopics)
	}
}

func TestNormLetter(t *testing.T) {
	for in, want := range map[string]string{"a": "A", " B ": "B", "в": "B", "С": "C", "д": "D", "4": "D", "": "", "AB": ""} {
		if got := normLetter(in); got != want {
			t.Errorf("normLetter(%q) = %q, ожидали %q", in, got, want)
		}
	}
}

// Верный ответ не должен угадываться по длине: в составленных вручную тестах он часто самый
// подробный. Допускаем не больше доли случайного выбора (1 из 4) и ни одного явного перекоса.
func TestAnswerLengthDoesNotGiveAway(t *testing.T) {
	all := allQuestions()
	longest := 0
	for _, q := range all {
		l := func(s string) int { return len([]rune(s)) }
		mx := 0
		for _, o := range q.Options[1:] {
			mx = max(mx, l(o))
		}
		if l(q.Options[q.Answer]) > mx {
			longest++
		}
		if float64(l(q.Options[q.Answer])) > float64(mx)*1.3 && l(q.Options[q.Answer])-mx > 15 {
			t.Errorf("%s: верный ответ заметно длиннее остальных (%d против %d)", q.ID, l(q.Options[q.Answer]), mx)
		}
	}
	if longest*4 > len(all) {
		t.Errorf("верный ответ самый длинный в %d задачах из %d — больше, чем при случайном выборе", longest, len(all))
	}
}
