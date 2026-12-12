// Package xlsx пишет простые книги Excel (.xlsx) без внешних зависимостей: листы с заголовком,
// строки из чисел, текста и дат, закреплённая первая строка и автофильтр. Формулы не поддерживаются —
// текст, начинающийся с «=», «+», «-» или «@», сохраняется как строка и не исполняется в Excel.
package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

// Sheet — лист книги. Cell — string, int, int64, float64, bool, time.Time, *float64, *time.Time или nil.
type Sheet struct {
	Name   string
	Header []string
	Rows   [][]any
	Widths []float64 // ширина колонок в символах; пусто — по содержимому
}

type Book struct{ Sheets []*Sheet }

func (b *Book) Add(name string, header []string) *Sheet {
	sh := &Sheet{Name: name, Header: header}
	b.Sheets = append(b.Sheets, sh)
	return sh
}

func (sh *Sheet) Append(cells ...any) { sh.Rows = append(sh.Rows, cells) }

// Write сохраняет книгу. Имена листов обрезаются до 31 символа и очищаются от запрещённых знаков.
func (b *Book) Write(w io.Writer) error {
	if len(b.Sheets) == 0 {
		return fmt.Errorf("xlsx: в книге нет листов")
	}
	zw := zip.NewWriter(w)
	file := func(name, body string) error {
		f, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = io.WriteString(f, xml.Header+body)
		return err
	}
	var ct, rels, sheets strings.Builder
	names := map[string]bool{}
	for i, sh := range b.Sheets {
		n := i + 1
		fmt.Fprintf(&ct, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, n)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, n, n)
		name := sheetName(sh.Name, n, names)
		fmt.Fprintf(&sheets, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, esc(name), n, n)
		if err := file(fmt.Sprintf("xl/worksheets/sheet%d.xml", n), sheetXML(sh)); err != nil {
			return err
		}
	}
	steps := []struct{ name, body string }{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
			`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` +
			ct.String() + `</Types>`},
		{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>` +
			sheets.String() + `</sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + rels.String() +
			fmt.Sprintf(`<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>`, len(b.Sheets)+1) +
			`</Relationships>`},
		// стили: 0 — обычный, 1 — заголовок (жирный, заливка), 2 — дата, 3 — дата и время, 4 — дробное число 0.00
		{"xl/styles.xml", `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
			`<numFmts count="2"><numFmt numFmtId="164" formatCode="dd.mm.yyyy"/><numFmt numFmtId="165" formatCode="dd.mm.yyyy hh:mm"/></numFmts>` +
			`<fonts count="2"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font></fonts>` +
			`<fills count="3"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill>` +
			`<fill><patternFill patternType="solid"><fgColor rgb="FFE8EEF7"/><bgColor indexed="64"/></patternFill></fill></fills>` +
			`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` +
			`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
			`<cellXfs count="5"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>` +
			`<xf numFmtId="0" fontId="1" fillId="2" borderId="0" xfId="0" applyFont="1" applyFill="1"/>` +
			`<xf numFmtId="164" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>` +
			`<xf numFmtId="165" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>` +
			`<xf numFmtId="2" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/></cellXfs>` +
			`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`},
	}
	for _, s := range steps {
		if err := file(s.name, s.body); err != nil {
			return err
		}
	}
	return zw.Close()
}

// Bytes — книга целиком в памяти.
func (b *Book) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	err := b.Write(&buf)
	return buf.Bytes(), err
}

func sheetName(name string, n int, used map[string]bool) string {
	name = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`[]:*?/\`, r) {
			return '_'
		}
		return r
	}, strings.TrimSpace(name))
	if name == "" {
		name = fmt.Sprintf("Лист%d", n)
	}
	if utf8.RuneCountInString(name) > 31 {
		name = string([]rune(name)[:31])
	}
	base := name
	for i := 2; used[strings.ToLower(name)]; i++ {
		suffix := fmt.Sprintf(" (%d)", i)
		r := []rune(base)
		if len(r)+len(suffix) > 31 {
			r = r[:31-len(suffix)]
		}
		name = string(r) + suffix
	}
	used[strings.ToLower(name)] = true
	return name
}

// colName: 0 → A, 25 → Z, 26 → AA.
func colName(i int) string {
	s := ""
	for i++; i > 0; i = (i - 1) / 26 {
		s = string(rune('A'+(i-1)%26)) + s
	}
	return s
}

var excelEpoch = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)

func sheetXML(sh *Sheet) string {
	cols := len(sh.Header)
	for _, r := range sh.Rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	widths := make([]float64, cols)
	for i := range widths {
		if i < len(sh.Widths) && sh.Widths[i] > 0 {
			widths[i] = sh.Widths[i]
			continue
		}
		w := 8.0
		measure := func(v any) {
			n := float64(utf8.RuneCountInString(fmt.Sprint(deref(v))))
			if _, ok := deref(v).(time.Time); ok {
				n = 16
			}
			if n+2 > w {
				w = n + 2
			}
		}
		if i < len(sh.Header) {
			measure(sh.Header[i])
		}
		for j, r := range sh.Rows {
			if j > 200 {
				break
			}
			if i < len(r) {
				measure(r[i])
			}
		}
		widths[i] = math.Min(w, 60)
	}
	var b strings.Builder
	b.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
	b.WriteString(`<sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews>`)
	if cols > 0 {
		b.WriteString(`<cols>`)
		for i, w := range widths {
			fmt.Fprintf(&b, `<col min="%d" max="%d" width="%.1f" customWidth="1"/>`, i+1, i+1, w)
		}
		b.WriteString(`</cols>`)
	}
	b.WriteString(`<sheetData>`)
	row := func(n int, cells []any, header bool) {
		fmt.Fprintf(&b, `<row r="%d">`, n)
		for i, v := range cells {
			ref := fmt.Sprintf("%s%d", colName(i), n)
			style := 0
			if header {
				style = 1
			}
			writeCell(&b, ref, deref(v), style)
		}
		b.WriteString(`</row>`)
	}
	if len(sh.Header) > 0 {
		hs := make([]any, len(sh.Header))
		for i, h := range sh.Header {
			hs[i] = h
		}
		row(1, hs, true)
	}
	for i, r := range sh.Rows {
		row(i+2, r, false)
	}
	b.WriteString(`</sheetData>`)
	if len(sh.Header) > 0 && len(sh.Rows) > 0 {
		fmt.Fprintf(&b, `<autoFilter ref="A1:%s%d"/>`, colName(cols-1), len(sh.Rows)+1)
	}
	b.WriteString(`</worksheet>`)
	return b.String()
}

func deref(v any) any {
	switch x := v.(type) {
	case *float64:
		if x == nil {
			return nil
		}
		return *x
	case *time.Time:
		if x == nil {
			return nil
		}
		return *x
	case *int:
		if x == nil {
			return nil
		}
		return *x
	}
	return v
}

func writeCell(b *strings.Builder, ref string, v any, style int) {
	num := func(f float64, st int) {
		if math.IsNaN(f) || math.IsInf(f, 0) { // в Excel таких чисел нет — оставляем ячейку пустой
			return
		}
		fmt.Fprintf(b, `<c r="%s" s="%d"><v>%s</v></c>`, ref, st, trimFloat(f))
	}
	switch x := v.(type) {
	case nil:
		return
	case int:
		num(float64(x), style)
	case int64:
		num(float64(x), style)
	case float64:
		st := style
		if st == 0 && x != math.Trunc(x) {
			st = 4
		}
		num(x, st)
	case bool:
		s := "нет"
		if x {
			s = "да"
		}
		writeString(b, ref, s, style)
	case time.Time:
		if x.IsZero() {
			return
		}
		loc, err := time.LoadLocation("Europe/Moscow")
		if err != nil {
			loc = time.FixedZone("MSK", 3*3600)
		}
		lt := x.In(loc)
		days := time.Date(lt.Year(), lt.Month(), lt.Day(), lt.Hour(), lt.Minute(), lt.Second(), 0, time.UTC).Sub(excelEpoch).Hours() / 24
		st := 3
		if lt.Hour() == 0 && lt.Minute() == 0 && lt.Second() == 0 {
			st = 2
		}
		num(days, st)
	default:
		writeString(b, ref, fmt.Sprint(x), style)
	}
}

func writeString(b *strings.Builder, ref, s string, style int) {
	s = strings.Map(func(r rune) rune { // управляющие символы XML 1.0 не допускает
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' {
			return -1
		}
		return r
	}, s)
	if utf8.RuneCountInString(s) > 32000 { // предел ячейки Excel — 32 767
		s = string([]rune(s)[:32000]) + "…"
	}
	fmt.Fprintf(b, `<c r="%s" t="inlineStr" s="%d"><is><t xml:space="preserve">%s</t></is></c>`, ref, style, esc(s))
}

func trimFloat(f float64) string {
	s := fmt.Sprintf("%.6f", f)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "-0" {
		return "0"
	}
	return s
}

func esc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
