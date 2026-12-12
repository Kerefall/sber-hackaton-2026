package llm

import (
	"strings"
	"testing"
)

func TestMaskPII(t *testing.T) {
	in := "Привет, Анна! Пиши на anna.ivanova@mail.ru или +7 (912) 345-67-89, телега @anna_dev, vk.com/anna123. " +
		"СНИЛС 123-456-789 01, карта 4276 1234 5678 9012, паспорт 4510 123456, ИНН 770123456789."
	out := MaskPII(in)
	for _, leak := range []string{"Анна", "anna", "912", "345-67", "123-456-789", "4276", "123456", "770123456789"} {
		if strings.Contains(out, leak) {
			t.Errorf("leak %q in %q", leak, out)
		}
	}
	for _, keep := range []string{"Привет!", "[почта]", "[телефон]", "[ник]", "[ссылка на профиль]", "[СНИЛС]", "[номер карты]", "[паспорт]", "[ИНН]"} {
		if !strings.Contains(out, keep) {
			t.Errorf("missing %q in %q", keep, out)
		}
	}
	// обычный текст про учёбу не трогаем
	plain := "Учусь на 3 курсе, готов 10 часов в неделю, SQL знаю на 2 из 5, в 2025 году была стажировка."
	if MaskPII(plain) != plain {
		t.Fatalf("changed: %q", MaskPII(plain))
	}
	r := ScrubRequest(Request{SystemDynamic: "почта a@b.ru", Messages: []Message{{Role: "user", Content: "звони 89123456789"}}, Fallback: "x"})
	if strings.Contains(r.SystemDynamic, "a@b.ru") || strings.Contains(r.Messages[0].Content, "8912") || r.Fallback != "x" {
		t.Fatalf("%+v", r)
	}
}
