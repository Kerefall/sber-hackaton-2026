package csvimport

import (
	"strings"
	"testing"
)

// FuzzParse: любые байты дают результат или понятную ошибку, но не панику; число строк в отчёте
// не превышает число строк файла, а номера строк в ошибках указывают внутрь файла.
func FuzzParse(f *testing.F) {
	for _, k := range Kinds {
		if tpl, err := Template(k); err == nil {
			f.Add(k, []byte(tpl))
		}
	}
	f.Add("courses", []byte("\ufeffназвание;часы\n\"Курс; с точкой\";12\n"))
	f.Add("vacancies", []byte("title,company,skills\n\"a\nb\",c,\"sql:3, python\"\n"))
	f.Add("events", []byte("title,starts_at\nx,32.13.2026 25:61\n"))
	f.Add("skills", []byte{0xcf, 0xf0, 0xe8, 0xe2, 0xe5, 0xf2, '\n'}) // Windows-1251
	f.Fuzz(func(t *testing.T, kind string, data []byte) {
		if len(data) > 1<<16 {
			return
		}
		res, err := Parse(kind, data, func(s string) (string, bool) { return strings.ToLower(s), s != "" })
		if err != nil {
			return
		}
		lines := strings.Count(string(data), "\n") + 1
		if res.Rows > lines {
			t.Fatalf("строк в отчёте %d больше, чем в файле %d", res.Rows, lines)
		}
		for _, e := range res.Errors {
			if e.Line < 0 || e.Line > lines+1 {
				t.Fatalf("ошибка указывает на строку %d из %d", e.Line, lines)
			}
		}
	})
}
