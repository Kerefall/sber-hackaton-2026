package skillcheck

import "testing"

// FuzzValidate: проверка черновика задачи не паникует на любом вводе.
func FuzzValidate(f *testing.F) {
	f.Add("Какой оператор фильтрует строки?", "WHERE", "ORDER BY", "", "LIMIT", 0)
	f.Add("", "", "", "", "", -1)
	f.Fuzz(func(t *testing.T, text, a, b, c, d string, answer int) {
		q := Question{Text: text, Options: []string{a, b, c, d}, Answer: answer}
		rep := Validate(q, []Question{{Text: text, Options: []string{a, b, c, d}}})
		if (answer < 0 || answer > 3) && len(rep.Errors) == 0 {
			t.Fatalf("неверный индекс ответа %d не отклонён", answer)
		}
	})
}
