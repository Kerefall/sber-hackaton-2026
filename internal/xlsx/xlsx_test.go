package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"math"
	"strings"
	"testing"
	"time"
)

func readZip(t *testing.T, data []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		out[f.Name] = string(b)
		// каждая часть — корректный XML
		dec := xml.NewDecoder(bytes.NewReader(b))
		for {
			if _, err := dec.Token(); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("%s: некорректный XML: %v", f.Name, err)
			}
		}
	}
	return out
}

func TestBookStructure(t *testing.T) {
	b := &Book{}
	sh := b.Add("Студенты: итоги/2026", []string{"Имя", "Курс", "Доля", "Дата", "Пусто"})
	f := 0.25
	when := time.Date(2026, 12, 12, 9, 30, 0, 0, time.UTC) // 12:30 МСК
	sh.Append("Анна <&> \"Смирнова\"", 3, 0.5, when, nil)
	sh.Append("=HYPERLINK(\"http://evil\")", int64(4), &f, (*time.Time)(nil), (*float64)(nil))
	sh.Append("с\x01управляющим", true, math.NaN(), time.Time{}, "")
	b.Add("Студенты: итоги/2026", []string{"x"}) // такое же имя — получит суффикс
	data, err := b.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	files := readZip(t, data)
	for _, name := range []string{"[Content_Types].xml", "_rels/.rels", "xl/workbook.xml", "xl/_rels/workbook.xml.rels",
		"xl/styles.xml", "xl/worksheets/sheet1.xml", "xl/worksheets/sheet2.xml"} {
		if _, ok := files[name]; !ok {
			t.Fatalf("нет части %s", name)
		}
	}
	wb := files["xl/workbook.xml"]
	if !strings.Contains(wb, `name="Студенты_ итоги_2026"`) || !strings.Contains(wb, `name="Студенты_ итоги_2026 (2)"`) {
		t.Fatalf("имена листов: %s", wb)
	}
	s1 := files["xl/worksheets/sheet1.xml"]
	for _, want := range []string{
		`<c r="A1" t="inlineStr" s="1">`,                                       // заголовок жирный
		`Анна &lt;&amp;&gt; &#34;Смирнова&#34;`,                                // экранирование
		`<c r="B2" s="0"><v>3</v></c>`,                                         // целое
		`<c r="C2" s="4"><v>0.5</v></c>`,                                       // дробное с форматом
		`<c r="D2" s="3"><v>46368.520833</v></c>`,                              // дата и время в МСК
		`<c r="A3" t="inlineStr" s="0"><is><t xml:space="preserve">=HYPERLINK`, // формула — только текст
		`<c r="C3" s="4"><v>0.25</v></c>`,                                      // *float64
		`<t xml:space="preserve">суправляющим</t>`,                             // управляющий символ вырезан
		`<t xml:space="preserve">да</t>`,                                       // bool
		`<pane ySplit="1"`, `<autoFilter ref="A1:E4"/>`,
	} {
		if !strings.Contains(s1, want) {
			t.Errorf("нет %q в листе", want)
		}
	}
	if strings.Contains(s1, `r="E2"`) || strings.Contains(s1, `r="D3"`) || strings.Contains(s1, `r="C4"`) || strings.Contains(s1, `r="D4"`) {
		t.Error("nil, NaN и нулевая дата должны давать пустую ячейку")
	}
	if strings.Contains(s1, "<f>") {
		t.Error("формул быть не должно")
	}
}

func TestColName(t *testing.T) {
	for i, want := range map[int]string{0: "A", 25: "Z", 26: "AA", 27: "AB", 701: "ZZ", 702: "AAA"} {
		if got := colName(i); got != want {
			t.Errorf("colName(%d) = %s, want %s", i, got, want)
		}
	}
	if (&Book{}).Write(io.Discard) == nil {
		t.Error("пустая книга — ошибка")
	}
}
