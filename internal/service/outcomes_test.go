package service

import "testing"

func TestDetectOutcome(t *testing.T) {
	cases := map[string]string{
		"Ура, меня взяли на стажировку в Яндекс!":        "internship",
		"Я получила оффер от банка":                      "offer",
		"Наконец устроился на работу аналитиком":         "job",
		"Меня пригласили на собеседование в Ozon":        "interview",
		"Вышла на работу в понедельник":                  "job",
		"Меня не взяли на стажировку":                    "",
		"Как получить оффер без опыта?":                  "",
		"Хочу устроиться на работу аналитиком":           "",
		"Мой друг рассказывал, как искать стажировку":    "",
		"Если пригласили на собеседование, что говорить": "",
		"Хочу найти работу, чтобы взяли на стажировку":   "",
	}
	for text, want := range cases {
		got := detectOutcome(text)
		switch {
		case want == "" && got != nil:
			t.Errorf("%q: не ожидали результата, получили %s", text, got.Kind)
		case want != "" && (got == nil || got.Kind != want):
			t.Errorf("%q: ожидали %s, получили %+v", text, want, got)
		}
	}
}

func TestDetectRejection(t *testing.T) {
	for text, want := range map[string]bool{
		"Меня не взяли на стажировку":          true,
		"Сегодня пришёл отказ из банка":        true,
		"Завалила собеседование, расстроилась": true,
		"Что делать, если отказали?":           false,
		"Меня взяли на стажировку":             false,
	} {
		if got := detectRejection(text); got != want {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
}
