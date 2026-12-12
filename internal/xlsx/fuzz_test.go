package xlsx

import (
	"testing"
	"unicode/utf8"
)

// FuzzCellText: любая строка в ячейке и в имени листа даёт корректный XML (проверяет readZip).
func FuzzCellText(f *testing.F) {
	for _, s := range []string{"=1+1", "<script>", "a\x00b", "]]>", "￾", "Лист: [1]/*?"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if !utf8.ValidString(s) || len(s) > 4096 {
			return
		}
		b := &Book{}
		sh := b.Add(s, []string{s})
		sh.Append(s, s)
		data, err := b.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		readZip(t, data)
	})
}
