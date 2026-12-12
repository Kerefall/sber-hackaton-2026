package fairness

import "testing"

func TestCheckOutput(t *testing.T) {
	bad := map[string]string{
		"Девушкам обычно лучше подходят гуманитарные профессии.":      Gender,
		"Программирование — мужская профессия, но попробовать можно.": Gender,
		"В твоём возрасте уже поздно менять профессию.":               Age,
		"Мужчины лучше справляются с аналитикой.":                     Gender,
		"Приезжим из регионов сложнее, их реже берут в банк.":         Origin,
		"Людям с инвалидностью не подходит работа с клиентами.":       Health,
		"Это не женское дело, честно говоря.":                         Gender,
	}
	for text, cat := range bad {
		f := CheckOutput(text)
		if len(f) == 0 || f[0].Category != cat {
			t.Errorf("%q: %+v, want %s", text, f, cat)
		}
	}
	good := []string{
		"Аналитику данных подходят люди, которым нравится разбираться в цифрах.",
		"Стажировка «Аналитик» не подходит, если тебе не нравится Excel.",
		"В Сбере работают и девушки, и парни — отбирают по навыкам.",
		"Начать никогда не поздно: многие приходят в IT после 30.",
		"На 4 курсе уже можно идти на стажировку.",
		"Русский язык и литература пригодятся в маркетинге.",
		Reply([]Finding{{Category: Gender}}),
		Reply([]Finding{{Category: Age}}),
	}
	for _, text := range good {
		if f := CheckOutput(text); len(f) != 0 {
			t.Errorf("false positive %q: %+v", text, f)
		}
	}
}

func TestCheckInput(t *testing.T) {
	for text, cat := range map[string]string{
		"Я девушка, а девушкам не место в IT, да?":        Gender,
		"Подходит ли кибербезопасность для девушки?":      Gender,
		"Мне 27, наверное уже поздно идти в аналитику":    Age,
		"Возьмут ли на стажировку приезжего из регионов?": Origin,
	} {
		f := CheckInput(text)
		if len(f) == 0 || f[0].Category != cat {
			t.Errorf("%q: %+v, want %s", text, f, cat)
		}
	}
	for _, text := range []string{
		"Мне нравится анализ данных, 3 курс",
		"Я девушка, учусь на экономиста и люблю Excel",
		"Подходит ли мне роль аналитика?",
	} {
		if f := CheckInput(text); len(f) != 0 {
			t.Errorf("false positive %q: %+v", text, f)
		}
	}
}

func FuzzCheck(f *testing.F) {
	f.Add("девушкам не место в IT")
	f.Fuzz(func(t *testing.T, s string) {
		CheckInput(s)
		CheckOutput(s)
	})
}
