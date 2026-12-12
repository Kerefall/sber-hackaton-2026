// Package csvimport разбирает таблицы каталога (навыки, роли, курсы, мероприятия, вакансии),
// выгруженные из Excel или Google Таблиц. Заголовки — по-русски или по-английски, разделитель
// определяется сам (запятая, точка с запятой, табуляция), кодировка — UTF-8 (с BOM или без) или Windows-1251.
package csvimport

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"

	"github.com/pulse/career-assistant/internal/domain"
)

const MaxRows = 5000

var Kinds = []string{"skills", "roles", "courses", "events", "vacancies"}

// RowError — ошибка в конкретной строке файла (нумерация как в Excel: заголовок — строка 1).
type RowError struct {
	Line   int    `json:"line"`
	Column string `json:"column,omitempty"`
	Error  string `json:"error"`
}

// VacancyRow — вакансия и ссылка на роль (external_id или id), как в выгрузках HR-систем.
type VacancyRow struct {
	domain.Vacancy
	RoleRef string
}

type Result struct {
	Kind      string
	Encoding  string // utf-8 | windows-1251
	Delimiter string
	Columns   []string // распознанные колонки
	Ignored   []string // колонки, которые не используются
	Rows      int
	Skills    []domain.Skill
	Roles     []domain.JobRole
	Courses   []domain.Course
	Events    []domain.Event
	Vacancies []VacancyRow
	Errors    []RowError
}

// колонки по видам: каноническое имя → синонимы (сравниваются без регистра, пробелов и «_»)
var columns = map[string]map[string][]string{
	"skills": {
		"id": {"id", "код", "slug"}, "name": {"name", "название", "навык"}, "category": {"category", "категория", "тип"},
		"aliases": {"aliases", "синонимы"},
	},
	"roles": {
		"external_id": {"externalid", "внешнийid", "код"}, "title": {"title", "название", "роль", "должность"},
		"area": {"area", "направление", "область"}, "description": {"description", "описание"},
		"day_in_life": {"dayinlife", "деньизжизни", "типичныйдень"}, "skills": {"skills", "навыки"},
		"tags": {"tags", "теги", "интересы"}, "values": {"values", "ценности"},
		"salary_from": {"salaryfrom", "зарплатаот"}, "salary_to": {"salaryto", "зарплатадо"},
		"outlook": {"outlook", "перспективы"}, "entry_level": {"entrylevel", "входнойуровень", "какначать"},
	},
	"courses": {
		"external_id": {"externalid", "внешнийid", "код"}, "title": {"title", "название", "курс"},
		"description": {"description", "описание"}, "provider": {"provider", "организатор", "провайдер", "школа"},
		"format": {"format", "формат"}, "level": {"level", "уровень"},
		"duration_hours": {"durationhours", "часы", "длительность", "длительностьчасы", "часов"},
		"skills":         {"skills", "навыки"}, "url": {"url", "ссылка"}, "price": {"price", "цена", "стоимость"},
		"starts_at": {"startsat", "старт", "датастарта", "начало"}, "is_active": {"isactive", "активен", "активно", "активный"},
	},
	"events": {
		"external_id": {"externalid", "внешнийid", "код"}, "title": {"title", "название", "мероприятие"},
		"kind": {"kind", "тип", "вид"}, "description": {"description", "описание"},
		"expert_name": {"expertname", "эксперт", "спикер"}, "expert_position": {"expertposition", "должностьэксперта", "должностьспикера"},
		"starts_at": {"startsat", "дата", "начало", "датаивремя"}, "duration_min": {"durationmin", "длительностьмин", "минут"},
		"format": {"format", "формат"}, "location": {"location", "место", "адрес"}, "skills": {"skills", "навыки"},
		"roles": {"roles", "roleids", "роли"}, "url": {"url", "ссылка"}, "capacity": {"capacity", "мест", "вместимость", "количествомест"},
	},
	"vacancies": {
		"external_id": {"externalid", "внешнийid", "код"}, "title": {"title", "название", "вакансия", "должность"},
		"company": {"company", "компания", "работодатель"}, "role": {"role", "roleid", "roleexternalid", "роль"},
		"level": {"level", "уровень"}, "description": {"description", "описание"}, "skills": {"skills", "навыки", "требования"},
		"city": {"city", "город"}, "format": {"format", "формат"}, "salary_from": {"salaryfrom", "зарплатаот"},
		"salary_to": {"salaryto", "зарплатадо"}, "url": {"url", "ссылка"}, "is_active": {"isactive", "активна", "активно"},
		"published_at": {"publishedat", "опубликована", "датапубликации"},
	},
}

var required = map[string][]string{
	"skills": {"name"}, "roles": {"title", "skills"}, "courses": {"title", "skills"},
	"events": {"title", "starts_at"}, "vacancies": {"title", "role"},
}

// Template — шаблон таблицы с заголовком и строкой-примером.
func Template(kind string) (string, error) {
	ex, ok := templates[kind]
	if !ok {
		return "", fmt.Errorf("%w: вид — один из %s", domain.ErrValidation, strings.Join(Kinds, ", "))
	}
	return "\ufeff" + ex, nil
}

var templates = map[string]string{
	"skills": "id;название;категория;синонимы\r\n" +
		"power_bi;Power BI;hard;пауэр би, PowerBI\r\n",
	"roles": "код;название;направление;описание;навыки;теги;ценности;зарплата от;зарплата до\r\n" +
		"bi-analyst;BI-аналитик;data;Строит дашборды для бизнеса;SQL:3:1, Power BI:3:0.8, коммуникация:3:0.5;анализ данных, визуализация;стабильность, удалённая работа;70000;120000\r\n",
	"courses": "код;название;организатор;формат;уровень;часы;навыки;ссылка;цена;старт;активен\r\n" +
		"pbi-101;Power BI с нуля;Пульс;online;beginner;24;Power BI:2, визуализация данных:1;https://example.com/pbi;0;2027-02-01;да\r\n",
	"events": "код;название;тип;эксперт;должность эксперта;дата;минут;формат;место;навыки;роли;мест\r\n" +
		"meetup-bi;Митап BI-аналитиков;meetup;Анна Смирнова;Lead BI;2027-02-15 18:30;90;offline;Коворкинг, ауд. 204;Power BI, SQL;bi-analyst;40\r\n",
	"vacancies": "код;название;компания;роль;уровень;навыки;город;формат;зарплата от;зарплата до;ссылка\r\n" +
		"hh-123;Стажёр BI-аналитик;Альфа;bi-analyst;internship;SQL:2:1, Power BI:2:0.8;Москва;hybrid;50000;60000;https://example.com/v/123\r\n",
}

// Parse разбирает таблицу. normalize приводит название навыка к id справочника (ok=false — неизвестный навык:
// он остаётся как есть, и импорт сообщит о нём в отчёте).
func Parse(kind string, data []byte, normalize func(string) (string, bool)) (*Result, error) {
	cols, ok := columns[kind]
	if !ok {
		return nil, fmt.Errorf("%w: вид — один из %s", domain.ErrValidation, strings.Join(Kinds, ", "))
	}
	res := &Result{Kind: kind, Encoding: "utf-8"}
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	if !utf8.Valid(data) {
		dec, err := charmap.Windows1251.NewDecoder().Bytes(data)
		if err != nil {
			return nil, fmt.Errorf("%w: файл не в UTF-8 и не в Windows-1251", domain.ErrValidation)
		}
		data, res.Encoding = dec, "windows-1251"
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("%w: файл пустой", domain.ErrValidation)
	}
	delim := detectDelimiter(data)
	res.Delimiter = map[rune]string{',': ",", ';': ";", '\t': "tab"}[delim]
	r := csv.NewReader(bytes.NewReader(data))
	r.Comma = delim
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	r.ReuseRecord = false

	header, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("%w: не удалось прочитать заголовок: %v", domain.ErrValidation, err)
	}
	index := map[string]int{}
	for i, h := range header {
		key := normHeader(h)
		if key == "" {
			continue
		}
		found := ""
		for canon, syn := range cols {
			for _, s := range syn {
				if key == s {
					found = canon
				}
			}
		}
		if found == "" {
			res.Ignored = append(res.Ignored, strings.TrimSpace(h))
			continue
		}
		if _, dup := index[found]; dup {
			return nil, fmt.Errorf("%w: колонка %q встречается дважды", domain.ErrValidation, found)
		}
		index[found] = i
		res.Columns = append(res.Columns, found)
	}
	var missing []string
	for _, c := range required[kind] {
		if _, ok := index[c]; !ok {
			missing = append(missing, c)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: нет обязательных колонок: %s (шаблон: GET /api/v1/admin/import/csv/template?kind=%s)",
			domain.ErrValidation, strings.Join(missing, ", "), kind)
	}

	for line := 2; ; line++ {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			res.Errors = append(res.Errors, RowError{Line: line, Error: "не удалось разобрать строку: " + err.Error()})
			continue
		}
		row := rowReader{rec: rec, index: index, line: line, normalize: normalize}
		if row.empty() {
			continue
		}
		res.Rows++
		if res.Rows > MaxRows {
			return nil, fmt.Errorf("%w: не больше %d строк за раз — разбейте файл", domain.ErrValidation, MaxRows)
		}
		switch kind {
		case "skills":
			sk := domain.Skill{ID: row.str("id"), Name: row.str("name"), Aliases: row.list("aliases")}
			switch strings.ToLower(row.str("category")) {
			case "", "hard", "проф", "профессиональный", "hard skill":
				sk.Category = domain.SkillHard
			case "soft", "гибкий", "soft skill":
				sk.Category = domain.SkillSoft
			default:
				row.fail("category", "категория — hard или soft")
			}
			if sk.ID == "" {
				sk.ID = slug(sk.Name)
			}
			row.need("name", sk.Name)
			if row.ok() {
				res.Skills = append(res.Skills, sk)
			}
		case "roles":
			ro := domain.JobRole{ExternalID: row.str("external_id"), Title: row.str("title"), Area: row.str("area"),
				Description: row.str("description"), DayInLife: row.str("day_in_life"), Tags: row.list("tags"), Values: row.list("values"),
				SalaryFrom: row.int("salary_from"), SalaryTo: row.int("salary_to"), Outlook: row.str("outlook"), EntryLevel: row.str("entry_level"),
				Skills: row.required("skills")}
			row.need("title", ro.Title)
			if len(ro.Skills) == 0 && !row.failedOn("skills") {
				row.fail("skills", "нужен хотя бы один навык, например «SQL:3:1, Python:2:0.7» (навык:уровень:вес)")
			}
			if ro.Area == "" {
				ro.Area = "other"
			}
			ro.ExternalID = stableID(ro.ExternalID, "role", ro.Title)
			if row.ok() {
				res.Roles = append(res.Roles, ro)
			}
		case "courses":
			co := domain.Course{ExternalID: row.str("external_id"), Title: row.str("title"), Description: row.str("description"),
				Provider: row.str("provider"), Format: row.enum("format", "online", "offline", "hybrid"),
				Level: row.enum("level", "beginner", "intermediate", "advanced"), DurationHours: row.int("duration_hours"),
				URL: row.url("url"), Price: row.int("price"), StartsAt: row.timePtr("starts_at"), IsActive: row.bool("is_active", true)}
			for _, s := range row.skillSpecs("skills", 1) {
				co.Skills = append(co.Skills, domain.CourseSkill{Skill: s.skill, Gain: s.a})
			}
			row.need("title", co.Title)
			if len(co.Skills) == 0 && !row.failedOn("skills") {
				row.fail("skills", "нужен хотя бы один навык, например «SQL:2, Python:1» (навык:насколько поднимает уровень)")
			}
			co.ExternalID = stableID(co.ExternalID, "course", co.Title, co.Provider)
			if row.ok() {
				res.Courses = append(res.Courses, co)
			}
		case "events":
			ev := domain.Event{ExternalID: row.str("external_id"), Title: row.str("title"),
				Kind:        row.enum("kind", "masterclass", "meetup", "webinar", "hackathon", "excursion"),
				Description: row.str("description"), ExpertName: row.str("expert_name"), ExpertPosition: row.str("expert_position"),
				DurationMin: row.int("duration_min"), Format: row.enum("format", "online", "offline", "hybrid"), Location: row.str("location"),
				RoleIDs: row.list("roles"), URL: row.url("url"), Capacity: row.int("capacity")}
			for _, s := range row.skillSpecs("skills", 0) {
				ev.Skills = append(ev.Skills, s.skill)
			}
			if t := row.timePtr("starts_at"); t != nil {
				ev.StartsAt = *t
			} else {
				row.need("starts_at", "")
			}
			row.need("title", ev.Title)
			ev.ExternalID = stableID(ev.ExternalID, "event", ev.Title, ev.StartsAt.UTC().Format("2006-01-02T15:04"))
			if row.ok() {
				res.Events = append(res.Events, ev)
			}
		case "vacancies":
			v := VacancyRow{Vacancy: domain.Vacancy{ExternalID: row.str("external_id"), Title: row.str("title"), Company: row.str("company"),
				Level: row.enum("level", "internship", "junior", "trainee"), Description: row.str("description"), Skills: row.required("skills"),
				City: row.str("city"), Format: row.enum("format", "online", "offline", "hybrid", "remote"),
				SalaryFrom: row.int("salary_from"), SalaryTo: row.int("salary_to"), URL: row.url("url"), IsActive: row.bool("is_active", true)},
				RoleRef: row.str("role")}
			if t := row.timePtr("published_at"); t != nil {
				v.PublishedAt = *t
			}
			row.need("title", v.Title)
			row.need("role", v.RoleRef)
			v.ExternalID = stableID(v.ExternalID, "vacancy", v.Title, v.Company, v.City)
			if row.ok() {
				res.Vacancies = append(res.Vacancies, v)
			}
		}
		res.Errors = append(res.Errors, row.errs...)
	}
	if res.Rows == 0 {
		return nil, fmt.Errorf("%w: в файле нет строк с данными", domain.ErrValidation)
	}
	return res, nil
}

// detectDelimiter выбирает разделитель по заголовку: Excel в русской локали сохраняет CSV через «;».
func detectDelimiter(data []byte) rune {
	line := data
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		line = data[:i]
	}
	best, n := ',', bytes.Count(line, []byte(","))
	for _, d := range []rune{';', '\t'} {
		if c := bytes.Count(line, []byte(string(d))); c > n {
			best, n = d, c
		}
	}
	return best
}

// stableID — код записи, если в таблице его нет: из названия и уточняющих полей.
// Повторная загрузка того же файла обновляет записи, а не создаёт дубликаты.
func stableID(id, kind string, parts ...string) string {
	if id != "" {
		return id
	}
	for i, p := range parts {
		parts[i] = slug(p)
	}
	return "csv:" + kind + ":" + strings.Join(parts, ":")
}

func normHeader(h string) string {
	h = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))
	h = strings.ReplaceAll(h, "ё", "е")
	var b strings.Builder
	for _, r := range h {
		if r == ' ' || r == '_' || r == '-' || r == '.' || r == '(' || r == ')' || r == ',' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

var reSlug = regexp.MustCompile(`[^a-z0-9а-я]+`)

func slug(s string) string {
	return strings.Trim(reSlug.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "_"), "_")
}

type rowReader struct {
	rec       []string
	index     map[string]int
	line      int
	normalize func(string) (string, bool)
	errs      []RowError
}

func (r *rowReader) str(col string) string {
	i, ok := r.index[col]
	if !ok || i >= len(r.rec) {
		return ""
	}
	return strings.TrimSpace(r.rec[i])
}

func (r *rowReader) empty() bool {
	for _, c := range r.rec {
		if strings.TrimSpace(c) != "" {
			return false
		}
	}
	return true
}

func (r *rowReader) fail(col, msg string) {
	r.errs = append(r.errs, RowError{Line: r.line, Column: col, Error: msg})
}

func (r *rowReader) ok() bool { return len(r.errs) == 0 }

func (r *rowReader) failedOn(col string) bool {
	for _, e := range r.errs {
		if e.Column == col {
			return true
		}
	}
	return false
}

func (r *rowReader) need(col, v string) {
	if v == "" {
		r.fail(col, "обязательное поле не заполнено")
	}
}

// splitList делит ячейку по «,», «;», «|» и переводам строк. Запятая между цифрами — десятичная
// («Python:1,5»), по ней не делим.
func splitList(s string) []string {
	var out []string
	rs := []rune(s)
	start := 0
	flush := func(end int) {
		if p := strings.TrimSpace(string(rs[start:end])); p != "" {
			out = append(out, p)
		}
		start = end + 1
	}
	for i, r := range rs {
		if r == ';' || r == '|' || r == '\n' {
			flush(i)
		} else if r == ',' && !(i > 0 && i+1 < len(rs) && isDigit(rs[i-1]) && isDigit(rs[i+1])) {
			flush(i)
		}
	}
	flush(len(rs))
	return out
}

func isDigit(r rune) bool { return r >= '0' && r <= '9' }

func (r *rowReader) list(col string) []string { return splitList(r.str(col)) }

func parseNum(s string) (float64, error) {
	s = strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(s), " ", ""), " ", "")
	return strconv.ParseFloat(strings.ReplaceAll(s, ",", "."), 64)
}

func (r *rowReader) int(col string) int {
	s := r.str(col)
	if s == "" {
		return 0
	}
	f, err := parseNum(s)
	if err != nil || f < 0 {
		r.fail(col, fmt.Sprintf("ожидалось неотрицательное число, а не %q", s))
		return 0
	}
	return int(f)
}

func (r *rowReader) bool(col string, def bool) bool {
	switch strings.ToLower(r.str(col)) {
	case "":
		return def
	case "1", "да", "true", "yes", "y", "+", "активен", "активна":
		return true
	case "0", "нет", "false", "no", "n", "-":
		return false
	}
	r.fail(col, "ожидалось да/нет")
	return def
}

func (r *rowReader) enum(col string, allowed ...string) string {
	v := strings.ToLower(r.str(col))
	if v == "" {
		return ""
	}
	ru := map[string]string{"онлайн": "online", "офлайн": "offline", "оффлайн": "offline", "очно": "offline", "гибрид": "hybrid",
		"смешанный": "hybrid", "удалённо": "remote", "удаленно": "remote", "начальный": "beginner", "средний": "intermediate",
		"продвинутый": "advanced", "стажировка": "internship", "мастер-класс": "masterclass", "митап": "meetup", "вебинар": "webinar",
		"хакатон": "hackathon", "экскурсия": "excursion", "стажёр": "trainee", "стажер": "trainee"}
	if m, ok := ru[v]; ok {
		v = m
	}
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	r.fail(col, fmt.Sprintf("допустимо: %s", strings.Join(allowed, ", ")))
	return ""
}

func (r *rowReader) url(col string) string {
	v := r.str(col)
	if v != "" && !strings.HasPrefix(v, "https://") && !strings.HasPrefix(v, "http://") {
		r.fail(col, "ссылка должна начинаться с http:// или https://")
		return ""
	}
	return v
}

var timeLayouts = []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04",
	"2006-01-02", "02.01.2006 15:04", "02.01.2006", "02.01.06"}

func (r *rowReader) timePtr(col string) *time.Time {
	s := r.str(col)
	if s == "" {
		return nil
	}
	msk := time.FixedZone("MSK", 3*3600)
	for _, l := range timeLayouts {
		if t, err := time.ParseInLocation(l, s, msk); err == nil {
			return &t
		}
	}
	r.fail(col, fmt.Sprintf("не понял дату %q — используйте 2027-02-15 18:30 или 15.02.2027 18:30 (время московское)", s))
	return nil
}

type skillSpec struct {
	skill string
	a, b  float64
}

// skillSpecs разбирает «SQL:3:1, Python:2» — навык и до двух чисел.
func (r *rowReader) skillSpecs(col string, defA float64) []skillSpec {
	var out []skillSpec
	for _, item := range r.list(col) {
		parts := strings.Split(item, ":")
		name := strings.TrimSpace(parts[0])
		if name == "" {
			continue
		}
		s := skillSpec{skill: name, a: defA, b: 0}
		if id, ok := r.normalize(name); ok {
			s.skill = id
		}
		for i, p := range parts[1:] {
			if i > 1 {
				r.fail(col, fmt.Sprintf("«%s»: слишком много чисел — нужно навык:уровень:вес", item))
				break
			}
			f, err := parseNum(p)
			if err != nil || f < 0 {
				r.fail(col, fmt.Sprintf("«%s»: %q — не число", item, strings.TrimSpace(p)))
				continue
			}
			if i == 0 {
				s.a = f
			} else {
				s.b = f
			}
		}
		out = append(out, s)
	}
	return out
}

// required — требования ролей и вакансий: навык:уровень(1..5):вес(0..1).
func (r *rowReader) required(col string) []domain.RequiredSkill {
	var out []domain.RequiredSkill
	for _, s := range r.skillSpecs(col, 3) {
		if s.a < 1 || s.a > 5 {
			r.fail(col, fmt.Sprintf("«%s»: уровень должен быть от 1 до 5", s.skill))
			continue
		}
		w := s.b
		if w == 0 {
			w = 0.7
		}
		if w > 1 {
			r.fail(col, fmt.Sprintf("«%s»: вес — от 0 до 1", s.skill))
			continue
		}
		out = append(out, domain.RequiredSkill{Skill: s.skill, Level: s.a, Weight: w})
	}
	return out
}
