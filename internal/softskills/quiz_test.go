package softskills

import (
	"strings"
	"testing"
)

var knownSkills = map[string]bool{Communication: true, Teamwork: true, Critical: true, Creativity: true, Empathy: true, Leadership: true,
	TimeMgmt: true, Stress: true, Detail: true, Adaptability: true, Negotiation: true, Presentation: true}

func TestBankIsWellFormed(t *testing.T) {
	seen := map[string]bool{}
	measured := map[string]int{}
	for _, q := range Bank {
		if seen[q.ID] {
			t.Fatalf("duplicate id %s", q.ID)
		}
		seen[q.ID] = true
		if len(q.Options) != 4 {
			t.Fatalf("%s: want 4 options", q.ID)
		}
		for _, o := range q.Options {
			for s, p := range o.Points {
				if !knownSkills[s] || p < 0 || p > 3 {
					t.Fatalf("%s/%s: bad points %s=%v", q.ID, o.Key, s, p)
				}
			}
		}
		if len(q.Measures()) == 0 {
			t.Fatalf("%s measures nothing", q.ID)
		}
		for s := range q.Measures() {
			measured[s]++
		}
	}
	for s := range knownSkills {
		if measured[s] < 2 {
			t.Errorf("skill %s is measured by %d questions, want >= 2", s, measured[s])
		}
		if Tips[s] == "" {
			t.Errorf("no tip for %s", s)
		}
	}
}

func TestSelectCoversAllSkillsAndFollowsPriority(t *testing.T) {
	ids := Select(nil, DefaultLength)
	if len(ids) != DefaultLength {
		t.Fatalf("got %d questions", len(ids))
	}
	covered := map[string]bool{}
	for _, id := range ids {
		for s := range QuestionByID(id).Measures() {
			covered[s] = true
		}
	}
	for s := range knownSkills {
		if !covered[s] {
			t.Errorf("default selection misses %s", s)
		}
	}
	// при сильном приоритете навыка он измеряется не одной ситуацией
	ids = Select(map[string]float64{Detail: 10}, DefaultLength)
	n := 0
	for _, id := range ids {
		if _, ok := QuestionByID(id).Measures()[Detail]; ok {
			n++
		}
	}
	if n < 2 {
		t.Fatalf("priority skill measured %d times", n)
	}
}

func TestOrdersAreDeterministicPermutations(t *testing.T) {
	ids := Select(nil, 4)
	a, b := Orders("session-1", ids), Orders("session-1", ids)
	if strings.Join(a, ",") != strings.Join(b, ",") {
		t.Fatal("orders must be stable for the same seed")
	}
	for _, o := range a {
		if len(o) != 4 || !strings.Contains(o, "A") || !strings.Contains(o, "D") {
			t.Fatalf("bad permutation %q", o)
		}
	}
	v := View(QuestionByID(ids[0]), a[0], 1, 4)
	orig, ok := Original(a[0], "A")
	if !ok || v.Options[0].Text != QuestionByID(ids[0]).option(orig).Text {
		t.Fatal("shown A must map back to the original option")
	}
}

func TestParseAnswer(t *testing.T) {
	cases := []struct {
		in     string
		intent Intent
		key    string
	}{
		{"Б", IntentOption, "B"}, {"b", IntentOption, "B"}, {"  в. ", IntentOption, "C"}, {"3", IntentOption, "C"},
		{"вариант г", IntentOption, "D"}, {"Скорее А, потому что мне так спокойнее", IntentOption, "A"},
		{"б) хотя сомневаюсь", IntentOption, "B"}, {"C because", IntentOption, "C"},
		{"а мне кажется, лучше договориться", IntentUnknown, ""},
		{"в команде я бы всех выслушал", IntentUnknown, ""},
		{"пропусти", IntentSkip, ""}, {"не знаю", IntentSkip, ""},
		{"сначала выслушаю всех, а дальше предложу компромисс", IntentUnknown, ""},
		{"стоп", IntentStop, ""}, {"давай закончим", IntentStop, ""},
	}
	for _, c := range cases {
		i, k := ParseAnswer(c.in)
		if i != c.intent || k != c.key {
			t.Errorf("%q: got (%v,%q), want (%v,%q)", c.in, i, k, c.intent, c.key)
		}
	}
}

func TestMatchTextFindsParaphrase(t *testing.T) {
	q := QuestionByID("data_error")
	v := View(q, "ABCD", 1, 1)
	if got := MatchText("сначала перепроверю данные и все расчёты", v); got != "A" {
		t.Fatalf("got %q", got)
	}
	if got := MatchText("хм", v); got != "" {
		t.Fatalf("too short answer must not match, got %q", got)
	}
}

func TestScore(t *testing.T) {
	best := []Answer{{"data_error", "A"}, {"final_check", "A"}}
	worst := []Answer{{"data_error", "C"}, {"final_check", "B"}, {"new_tool", ""}}
	get := func(ss []SkillScore, s string) SkillScore {
		for _, x := range ss {
			if x.Skill == s {
				return x
			}
		}
		return SkillScore{}
	}
	b := get(Score(best), Detail)
	if b.Score != MaxScore || b.Answered != 2 {
		t.Fatalf("best detail: %+v", b)
	}
	w := Score(worst)
	if d := get(w, Detail); d.Score >= 50 || d.Answered != 2 {
		t.Fatalf("worst detail: %+v", d)
	}
	if a := get(w, Adaptability); a.Answered != 0 {
		t.Fatalf("skipped question must not count: %+v", a)
	}
}
