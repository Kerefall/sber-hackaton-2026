package matching

import (
	"strings"
	"testing"
)

func TestPhraseMatch(t *testing.T) {
	cases := []struct {
		text, alias string
		want        bool
	}{
		{"проверь мой уровень по информационной безопасности", "информационная безопасность", true},
		{"знаю основы компьютерных сетей", "компьютерные сети", true},
		{"занимался графическим дизайном", "графический дизайн", true},
		{"проводил интервью с пользователями", "интервью с пользователями", true},
		{"дизайна интерфейсов", "дизайн интерфейсов", true},
		{"информационная система безопасности", "информационная безопасность", false}, // слова не подряд
		{"безопасность информационная", "информационная безопасность", false},
		{"компьютерные игры", "компьютерные сети", false},
		{"python", "python", false}, // однословные синонимы ищутся другим способом
	}
	for _, c := range cases {
		got := phraseMatch(strings.Fields(NormalizeText(c.text)), NormalizeText(c.alias))
		if got != c.want {
			t.Errorf("phraseMatch(%q, %q) = %v, want %v", c.text, c.alias, got, c.want)
		}
	}
}
