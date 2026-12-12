package interview

import (
	"math/rand/v2"
	"strings"
	"testing"
)

func role() RoleInput {
	return RoleInput{Title: "Аналитик данных", TitleIn: "аналитиком данных",
		HardSkills: []string{"sql", "excel", "python"}, SoftSkills: []string{"communication", "critical_thinking"},
		SkillNames: map[string]string{"sql": "SQL", "excel": "Excel", "python": "Python", "figma": "Figma"}}
}

func TestPlan(t *testing.T) {
	for seed := uint64(0); seed < 30; seed++ {
		qs := Plan(role(), rand.New(rand.NewPCG(seed, 1)))
		if len(qs) != 6 {
			t.Fatalf("вопросов %d", len(qs))
		}
		kinds := []Kind{KindIntro, KindMotivation, KindSkill, KindSkill, KindBehavioral, KindBehavioral}
		ids := map[string]bool{}
		for i, q := range qs {
			if q.Kind != kinds[i] || q.N != i+1 {
				t.Fatalf("порядок: %+v", q)
			}
			if ids[q.ID] {
				t.Fatalf("повтор вопроса %s", q.ID)
			}
			ids[q.ID] = true
			if strings.Contains(q.Text, "%") {
				t.Fatalf("не подставлено: %q", q.Text)
			}
		}
		if qs[2].Skill != "sql" || qs[3].Skill != "excel" {
			t.Fatalf("вопросы по двум главным навыкам роли: %s %s", qs[2].Skill, qs[3].Skill)
		}
		if !strings.Contains(qs[1].Text, "аналитиком данных") {
			t.Fatalf("роль в вопросе о мотивации: %q", qs[1].Text)
		}
		for _, q := range qs[4:] { // нужные роли soft skills идут первыми
			if q.Soft != "communication" && q.Soft != "critical_thinking" {
				t.Fatalf("поведенческий вопрос не про навыки роли: %s", q.Soft)
			}
		}
	}
	// навык без своих вопросов — общий шаблон с названием
	r := role()
	r.HardSkills = []string{"figma"}
	qs := Plan(r, rand.New(rand.NewPCG(1, 2)))
	if !strings.Contains(qs[2].Text, "Figma") || qs[2].Skill != "figma" || qs[3].Kind != KindSkill {
		t.Fatalf("общий вопрос: %+v / %+v", qs[2], qs[3])
	}
}

func beh() Question {
	for _, q := range behavioralQuestions {
		if q.ID == "beh-stress" {
			return q
		}
	}
	panic("no")
}

func TestGrade(t *testing.T) {
	weak := Grade(beh(), "Ну я как бы справился")
	strong := Grade(beh(), "Когда я был на стажировке в банке, за 3 дня до сдачи отчёта заболел коллега. Я составил список задач, "+
		"расставил приоритеты и предупредил руководителя, что одну часть сдадим позже. Я договорился с аналитиком о помощи. "+
		"В итоге основной отчёт сдали вовремя, а оставшуюся часть — через 2 дня. Я понял, что о рисках надо говорить заранее.")
	if weak.Score > 2 || strong.Score < 4 {
		t.Fatalf("слабый %d, сильный %d (%v / %v)", weak.Score, strong.Score, weak.Improve, strong.Improve)
	}
	we := Grade(beh(), "Когда горели сроки на проекте, мы собрались, мы распределили работу и мы всё сделали за 2 дня, в итоге сдали вовремя и все были довольны результатом работы команды.")
	if !hasTip(we.Improve, "«мы»") {
		t.Fatalf("нужна подсказка про личный вклад: %v", we.Improve)
	}
	var sq Question
	for _, q := range skillQuestions {
		if q.ID == "sql-group" {
			sq = q
		}
	}
	good := Grade(sq, "Я бы отфильтровал заказы за прошлый месяц в WHERE, сгруппировал по клиенту через GROUP BY, посчитал SUM(amount), отсортировал ORDER BY по убыванию DESC и взял LIMIT 5.")
	bad := Grade(sq, "Я бы открыл таблицу и посмотрел глазами, кто больше всех купил, потом записал бы их в блокнот и отправил руководителю.")
	if good.Score <= bad.Score || len(good.Covered) < 4 || !hasTip(bad.Improve, "Не хватает сути") {
		t.Fatalf("ключевые понятия: хороший %d %v, плохой %d %v", good.Score, good.Covered, bad.Score, bad.Improve)
	}
	if Grade(sq, "").Score != 1 {
		t.Fatal("пустой ответ — 1 балл")
	}
}

func hasTip(tips []string, sub string) bool {
	for _, t := range tips {
		if strings.Contains(t, sub) {
			return true
		}
	}
	return false
}

func TestSummarize(t *testing.T) {
	qs := Plan(role(), rand.New(rand.NewPCG(3, 4)))
	fbs := []Feedback{{Score: 5}, {Score: 4}, {Score: 2, Improve: []string{"Не хватает сути: …"}}, {Score: 3}, {Score: 4}, {Score: 2, Improve: []string{"Расскажите по схеме STAR: …"}}}
	s := Summarize(qs, fbs)
	if s.Score != 3.3 || len(s.Strongest) != 2 || s.Strongest[0] != 1 || len(s.Weakest) != 2 || s.WeakSkills[0] != qs[2].Skill || len(s.Focus) != 2 {
		t.Fatalf("итог: %+v", s)
	}
}

func TestBankIsConsistent(t *testing.T) {
	all := append(append(append(append([]Question(nil), introQuestions...), motivationQuestions...), behavioralQuestions...), skillQuestions...)
	seen := map[string]bool{}
	for _, q := range all {
		if seen[q.ID] || q.Text == "" || q.Hint == "" {
			t.Errorf("вопрос %s: повтор id или пусто", q.ID)
		}
		seen[q.ID] = true
		for _, k := range q.Keywords {
			if k != norm(k) {
				t.Errorf("%s: ключевое слово %q должно быть в нижнем регистре без ё", q.ID, k)
			}
		}
	}
}
