package officeread

import (
	"archive/zip"
	"bytes"
	"errors"
	"testing"

	"github.com/pulse/career-assistant/internal/xlsx"
)

func TestReadXLSXRoundTrip(t *testing.T) {
	var b xlsx.Book
	sh := b.Add("Тест", []string{"PersonId", "Балл", "Текст"})
	sh.Append(1, 7.5, "a & <b>")
	sh.Append(2, nil, "второй")
	data, err := b.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	sheets, err := ReadXLSX(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(sheets) != 1 || sheets[0].Name != "Тест" {
		t.Fatalf("sheets: %+v", sheets)
	}
	rows := sheets[0].Rows
	if len(rows) != 3 {
		t.Fatalf("rows: %q", rows)
	}
	if rows[0][0] != "PersonId" || rows[1][0] != "1" || rows[1][1] != "7.5" || rows[1][2] != "a & <b>" {
		t.Fatalf("row values: %q", rows)
	}
	if rows[2][1] != "" || rows[2][2] != "второй" {
		t.Fatalf("empty cell must stay in place: %q", rows[2])
	}
}

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	zw.Close()
	return buf.Bytes()
}

func TestReadXLSXSharedStringsAndGaps(t *testing.T) {
	data := zipOf(t, map[string]string{
		"xl/workbook.xml":            `<workbook xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Лист1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="rId1" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/sharedStrings.xml":       `<sst><si><t>Привет</t></si><si><r><t>со</t></r><r><t>ставная</t></r><rPh><t>x</t></rPh></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData>
			<row r="1"><c r="A1" t="s"><v>0</v></c><c r="C1" t="s"><v>1</v></c></row>
			<row r="3"><c r="B3" t="inlineStr"><is><t>инлайн</t></is></c><c r="D3" t="s"><v>99</v></c></row>
		</sheetData></worksheet>`,
	})
	sheets, err := ReadXLSX(data)
	if err != nil {
		t.Fatal(err)
	}
	r := sheets[0].Rows
	if len(r) != 3 || r[0][0] != "Привет" || r[0][1] != "" || r[0][2] != "составная" {
		t.Fatalf("row1: %q", r)
	}
	if r[1] != nil {
		t.Fatalf("missing row 2 must be empty: %q", r[1])
	}
	if r[2][1] != "инлайн" || r[2][3] != "" {
		t.Fatalf("row3 (bad shared index → empty): %q", r[2])
	}
}

func TestReadDOCX(t *testing.T) {
	data := zipOf(t, map[string]string{
		"word/document.xml": `<w:document xmlns:w="w"><w:body>
			<w:p><w:r><w:t>1: Стажер</w:t></w:r><w:r><w:t xml:space="preserve"> Java</w:t></w:r></w:p>
			<w:p></w:p>
			<w:tbl><w:tr><w:tc><w:p><w:r><w:t>в таблице</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
		</w:body></w:document>`,
	})
	ps, err := ReadDOCX(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 || ps[0] != "1: Стажер Java" || ps[1] != "в таблице" {
		t.Fatalf("paragraphs: %q", ps)
	}
}

func TestNotOffice(t *testing.T) {
	if _, err := ReadXLSX([]byte("not a zip")); !errors.Is(err, ErrFormat) {
		t.Fatalf("want ErrFormat, got %v", err)
	}
	if _, err := ReadDOCX(zipOf(t, map[string]string{"a.txt": "x"})); !errors.Is(err, ErrFormat) {
		t.Fatalf("want ErrFormat, got %v", err)
	}
}

func FuzzReadXLSX(f *testing.F) {
	var b xlsx.Book
	b.Add("s", []string{"a"}).Append(1)
	seed, _ := b.Bytes()
	f.Add(seed)
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = ReadXLSX(data)
		_, _ = ReadDOCX(data)
	})
}
