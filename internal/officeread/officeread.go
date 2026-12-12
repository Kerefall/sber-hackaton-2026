// Package officeread читает таблицы .xlsx и текст .docx без внешних зависимостей.
//
// Нужен для двух вещей: сборки каталога из выгрузок партнёра (cmd/catalogbuild)
// и импорта результатов тестов способностей, которые платформа выгружает в Excel.
// Читается только то, что нужно: значения ячеек и текст абзацев, без стилей и формул.
package officeread

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
)

// Ограничения против «zip-бомб» и случайно огромных файлов.
const (
	maxEntryBytes = 64 << 20 // распакованный XML одного листа
	maxCells      = 2_000_000
)

var ErrFormat = errors.New("officeread: файл не похож на документ Office")

// Sheet — лист книги: строки как срезы значений, пустые ячейки — "".
type Sheet struct {
	Name string
	Rows [][]string
}

func openZip(data []byte) (*zip.Reader, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFormat, err)
	}
	return zr, nil
}

func readEntry(zr *zip.Reader, name string) ([]byte, error) {
	for _, f := range zr.File {
		if f.Name == name {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			b, err := io.ReadAll(io.LimitReader(rc, maxEntryBytes+1))
			if err != nil {
				return nil, err
			}
			if len(b) > maxEntryBytes {
				return nil, fmt.Errorf("officeread: %s больше %d МБ", name, maxEntryBytes>>20)
			}
			return b, nil
		}
	}
	return nil, fmt.Errorf("%w: нет %s", ErrFormat, name)
}

// ---------- XLSX ----------

type xRel struct {
	ID     string `xml:"Id,attr"`
	Target string `xml:"Target,attr"`
}

// ReadXLSX возвращает все листы книги.
func ReadXLSX(data []byte) ([]Sheet, error) {
	zr, err := openZip(data)
	if err != nil {
		return nil, err
	}
	shared, err := sharedStrings(zr)
	if err != nil {
		return nil, err
	}
	wbXML, err := readEntry(zr, "xl/workbook.xml")
	if err != nil {
		return nil, err
	}
	var wb struct {
		Sheets []struct {
			Name string `xml:"name,attr"`
			RID  string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
		} `xml:"sheets>sheet"`
	}
	if err := xml.Unmarshal(wbXML, &wb); err != nil {
		return nil, fmt.Errorf("%w: workbook.xml: %v", ErrFormat, err)
	}
	relXML, err := readEntry(zr, "xl/_rels/workbook.xml.rels")
	if err != nil {
		return nil, err
	}
	var rels struct {
		Rels []xRel `xml:"Relationship"`
	}
	if err := xml.Unmarshal(relXML, &rels); err != nil {
		return nil, fmt.Errorf("%w: workbook.xml.rels: %v", ErrFormat, err)
	}
	target := map[string]string{}
	for _, r := range rels.Rels {
		t := strings.TrimPrefix(r.Target, "/")
		if !strings.HasPrefix(t, "xl/") {
			t = path.Join("xl", t)
		}
		target[r.ID] = t
	}
	cells := 0
	var out []Sheet
	for _, s := range wb.Sheets {
		file, ok := target[s.RID]
		if !ok {
			continue
		}
		raw, err := readEntry(zr, file)
		if err != nil {
			return nil, err
		}
		rows, n, err := parseSheet(raw, shared, maxCells-cells)
		if err != nil {
			return nil, fmt.Errorf("лист %q: %w", s.Name, err)
		}
		cells += n
		out = append(out, Sheet{Name: s.Name, Rows: rows})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: в книге нет листов", ErrFormat)
	}
	return out, nil
}

func sharedStrings(zr *zip.Reader) ([]string, error) {
	raw, err := readEntry(zr, "xl/sharedStrings.xml")
	if err != nil {
		if errors.Is(err, ErrFormat) {
			return nil, nil // книга без общих строк — допустимо
		}
		return nil, err
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var out []string
	var cur strings.Builder
	inSI, inT := false, false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: sharedStrings: %v", ErrFormat, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inSI = true
				cur.Reset()
			case "t":
				inT = inSI
			case "rPh": // фонетические подсказки — не часть текста
				if err := dec.Skip(); err != nil {
					return nil, err
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "si":
				out = append(out, cur.String())
				inSI = false
			case "t":
				inT = false
			}
		case xml.CharData:
			if inT {
				cur.Write(t)
			}
		}
	}
	return out, nil
}

// colIndex: "A1" → 0, "AB12" → 27.
func colIndex(ref string) int {
	n := 0
	for _, r := range ref {
		if r < 'A' || r > 'Z' {
			break
		}
		n = n*26 + int(r-'A'+1)
	}
	return n - 1
}

func parseSheet(raw []byte, shared []string, budget int) ([][]string, int, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var rows [][]string
	var row []string
	var cellType, cellRef string
	var val strings.Builder
	inV, inIS, inT := false, false, false
	cells := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, 0, fmt.Errorf("%w: %v", ErrFormat, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				row = nil
				// пропущенные строки сохраняют нумерацию: r="5" после r="2"
				for _, a := range t.Attr {
					if a.Name.Local == "r" {
						if n, err := strconv.Atoi(a.Value); err == nil {
							for len(rows) < n-1 && len(rows) < 1_000_000 {
								rows = append(rows, nil)
							}
						}
					}
				}
			case "c":
				cellType, cellRef = "", ""
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "t":
						cellType = a.Value
					case "r":
						cellRef = a.Value
					}
				}
				val.Reset()
			case "v":
				inV = true
			case "is":
				inIS = true
			case "t":
				inT = inIS
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v":
				inV = false
			case "is":
				inIS = false
			case "t":
				inT = false
			case "c":
				cells++
				if cells > budget {
					return nil, 0, fmt.Errorf("officeread: больше %d ячеек", maxCells)
				}
				v := val.String()
				if cellType == "s" {
					i, err := strconv.Atoi(strings.TrimSpace(v))
					if err != nil || i < 0 || i >= len(shared) {
						v = ""
					} else {
						v = shared[i]
					}
				}
				idx := len(row)
				if cellRef != "" {
					idx = colIndex(cellRef)
				}
				if idx < 0 || idx > 16383 {
					continue
				}
				for len(row) <= idx {
					row = append(row, "")
				}
				row[idx] = v
			case "row":
				rows = append(rows, row)
			}
		case xml.CharData:
			if inV || inT {
				val.Write(t)
			}
		}
	}
	return rows, cells, nil
}

// ---------- DOCX ----------

// ReadDOCX возвращает абзацы документа по порядку (включая абзацы внутри таблиц).
// Пустые абзацы отбрасываются.
func ReadDOCX(data []byte) ([]string, error) {
	zr, err := openZip(data)
	if err != nil {
		return nil, err
	}
	raw, err := readEntry(zr, "word/document.xml")
	if err != nil {
		return nil, err
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var out []string
	var cur strings.Builder
	inT := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: document.xml: %v", ErrFormat, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "p":
				cur.Reset()
			case "t":
				inT = true
			case "tab":
				cur.WriteByte(' ')
			case "br":
				cur.WriteByte(' ')
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inT = false
			case "p":
				if s := strings.TrimSpace(cur.String()); s != "" {
					out = append(out, s)
				}
			}
		case xml.CharData:
			if inT {
				cur.Write(t)
			}
		}
	}
	return out, nil
}
