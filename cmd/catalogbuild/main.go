// Command catalogbuild собирает каталог платформы из материалов партнёра (Сбер, «Пульс для студентов»):
//
//   - Должностные.docx — 36 профилей стажировок: из них получаются роли и вакансии-стажировки;
//     требования (Hard/Soft/английский) превращаются в навыки справочника с уровнями;
//   - Контент_раздел_Развитие.xlsx — статьи, видео и аудио раздела «Развитие»: обучающие материалы,
//     навыки которых определяются по названию и описанию.
//
// Модель компетенций Сбера 2026 и структура блоков взяты со слайдов «О Сбере и карьерных возможностях»
// и заданы в коде (internal/competency и таблица ролей ниже) — на слайдах это картинки, а не текст.
//
// Запуск:
//
//	go run ./cmd/catalogbuild -jobs data/partner/Должностные.docx \
//	    -content data/partner/Контент_раздел_Развитие.xlsx -out internal/seed/catalog_sber.json
//
// Выдуманного в результате нет: у материалов партнёра нет ссылок, цен и дат — эти поля остаются пустыми,
// мероприятий в выгрузке нет — их список пуст (добавляются через импорт каталога).
package main

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/pulse/career-assistant/internal/ability"
	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/officeread"
	"github.com/pulse/career-assistant/internal/service"
)

func main() {
	jobsPath := flag.String("jobs", "data/partner/Должностные.docx", "профили должностей (.docx)")
	contentPath := flag.String("content", "data/partner/Контент_раздел_Развитие.xlsx", "выгрузка контента (.xlsx)")
	basePath := flag.String("base", "internal/seed/catalog_demo.json", "откуда взять справочник навыков")
	out := flag.String("out", "internal/seed/catalog_sber.json", "куда записать каталог")
	logicPath := flag.String("logic", "data/partner/Тест способностей. Логическая секция.xlsx", "выгрузка логической секции")
	numericPath := flag.String("numeric", "data/partner/Тест способностей. Числовая секция.xlsx", "выгрузка числовой секции")
	normsOut := flag.String("norms", "internal/ability/norms.json", "куда записать распределение баллов")
	flag.Parse()

	if err := buildNorms([]string{*logicPath, *numericPath}, *normsOut); err != nil {
		log.Fatal(err)
	}

	cat, stats, err := build(*jobsPath, *contentPath, *basePath)
	if err != nil {
		log.Fatal(err)
	}
	b, err := json.MarshalIndent(cat, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*out, append(b, '\n'), 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Println(stats)
}

// buildNorms считает, сколько человек набрали каждый балл в каждой секции теста способностей.
// В файл попадают только счётчики — ни PersonId, ни дат.
func buildNorms(paths []string, out string) error {
	n := ability.Norms{}
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		sheets, err := officeread.ReadXLSX(raw)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		res, rep, err := ability.Parse(sheets[0].Rows)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		latest := map[string]ability.Result{}
		for _, r := range res {
			if cur, ok := latest[r.PersonID]; !ok || r.Attempt > cur.Attempt {
				latest[r.PersonID] = r
			}
		}
		if n[rep.Test] == nil {
			n[rep.Test] = map[string]int{}
		}
		for _, r := range latest {
			n[rep.Test][strconv.FormatFloat(r.Score, 'f', -1, 64)]++
		}
		fmt.Printf("%s: людей %d, незавершённых попыток %d, битых строк %d\n", rep.Test, len(latest), rep.InProgress, rep.Invalid)
	}
	b, err := json.MarshalIndent(n, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(out, append(b, '\n'), 0o644)
}

// Catalog — формат internal/seed (тот же, что у демо-каталога).
type Catalog struct {
	Source    string                  `json:"source"`
	Skills    []domain.Skill          `json:"skills"`
	Roles     []domain.JobRole        `json:"roles"`
	Courses   []domain.Course         `json:"courses"`
	Events    []any                   `json:"events"`
	Vacancies []service.ImportVacancy `json:"vacancies"`
}

func build(jobsPath, contentPath, basePath string) (*Catalog, string, error) {
	skills, err := baseSkills(basePath)
	if err != nil {
		return nil, "", err
	}
	known := map[string]bool{}
	for _, s := range skills {
		known[s.ID] = true
	}
	for id := range hardPatterns {
		if !known[id] {
			return nil, "", fmt.Errorf("шаблон для неизвестного навыка %s", id)
		}
	}
	for id := range softPatterns {
		if !known[id] {
			return nil, "", fmt.Errorf("шаблон для неизвестного навыка %s", id)
		}
	}

	jobsRaw, err := os.ReadFile(jobsPath)
	if err != nil {
		return nil, "", err
	}
	paras, err := officeread.ReadDOCX(jobsRaw)
	if err != nil {
		return nil, "", err
	}
	profiles := splitProfiles(paras)
	if len(profiles) != len(roleMeta) {
		return nil, "", fmt.Errorf("в документе %d профилей, в таблице ролей %d", len(profiles), len(roleMeta))
	}
	cat := &Catalog{
		Source: "Сбер «Пульс для студентов»: Должностные.docx, Контент_раздел_Развитие.xlsx, модель компетенций 2026",
		Skills: skills, Events: []any{},
	}
	for i, p := range profiles {
		meta := roleMeta[i]
		if !strings.EqualFold(normTitle(p.Title), normTitle(meta.Title)) {
			return nil, "", fmt.Errorf("профиль %d: %q не совпадает с таблицей (%q)", i+1, p.Title, meta.Title)
		}
		role, vac := buildRole(p, meta)
		if len(role.Skills) < 3 {
			return nil, "", fmt.Errorf("роль %q: найдено слишком мало навыков (%d)", p.Title, len(role.Skills))
		}
		cat.Roles = append(cat.Roles, role)
		cat.Vacancies = append(cat.Vacancies, vac)
	}

	contentRaw, err := os.ReadFile(contentPath)
	if err != nil {
		return nil, "", err
	}
	sheets, err := officeread.ReadXLSX(contentRaw)
	if err != nil {
		return nil, "", err
	}
	courses, tagged, err := buildContent(sheets[0].Rows)
	if err != nil {
		return nil, "", err
	}
	cat.Courses = courses
	stats := fmt.Sprintf("навыков %d, ролей %d, стажировок %d, материалов %d (с навыками %d)",
		len(cat.Skills), len(cat.Roles), len(cat.Vacancies), len(cat.Courses), tagged)
	return cat, stats, nil
}

// ---------- навыки ----------

// Новые навыки, которых нет в демо-справочнике, но которые требуют стажировки Сбера.
var extraSkills = []domain.Skill{
	{ID: "java", Name: "Java", Category: "hard", Aliases: []string{"джава", "java core", "spring", "kotlin"}},
	{ID: "devops", Name: "DevOps и инфраструктура", Category: "hard", Aliases: []string{"docker", "докер", "ci/cd", "kubernetes", "мониторинг", "devops"}},
	{ID: "bigdata", Name: "Big Data и ETL", Category: "hard", Aliases: []string{"hadoop", "spark", "etl", "big data", "биг дата"}},
	{ID: "cpp", Name: "C/C++", Category: "hard", Aliases: []string{"c++", "си++", "cuda", "плюсы"}},
	{ID: "embedded", Name: "Встраиваемые системы", Category: "hard", Aliases: []string{"микроконтроллеры", "arduino", "ардуино", "rtos", "электроника", "пайка"}},
	{ID: "robotics", Name: "Робототехника", Category: "hard", Aliases: []string{"ros", "роботы", "робототехника", "cad", "solidworks", "компас-3d"}},
	{ID: "android", Name: "Android-разработка", Category: "hard", Aliases: []string{"android", "андроид", "jetpack compose"}},
	{ID: "ios", Name: "iOS-разработка", Category: "hard", Aliases: []string{"ios", "swift", "swiftui", "айос"}},
	{ID: "pentest", Name: "Тестирование на проникновение", Category: "hard", Aliases: []string{"пентест", "ctf", "kali", "burp suite", "metasploit"}},
	{ID: "sales", Name: "Продажи и CRM", Category: "hard", Aliases: []string{"продажи", "crm", "работа с клиентами", "холодные звонки"}},
	{ID: "law", Name: "Право", Category: "hard", Aliases: []string{"юриспруденция", "право", "договоры", "консультантплюс", "гарант"}},
	{ID: "financial_markets", Name: "Финансовые рынки", Category: "hard", Aliases: []string{"трейдинг", "биржа", "ценные бумаги", "облигации", "акции"}},
	{ID: "risk_management", Name: "Кредитный анализ и риски", Category: "hard", Aliases: []string{"риск-менеджмент", "кредитование", "кредитный анализ", "оценка заемщика"}},
	{ID: "system_analysis", Name: "Системный анализ", Category: "hard", Aliases: []string{"системный анализ", "uml", "swagger", "openapi", "проектирование api"}},
	{ID: "vba", Name: "VBA и макросы", Category: "hard", Aliases: []string{"vba", "макросы"}},
	{ID: "client_focus", Name: "Клиентоцентричность", Category: "soft", Aliases: []string{"клиентоориентированность", "клиентоцентричность", "клиентский сервис"}},
	{ID: "responsibility", Name: "Ответственность и ориентация на результат", Category: "soft", Aliases: []string{"ответственность", "ориентация на результат", "нацеленность на результат", "проактивность"}},
}

// Алиасы демо-справочника, которые после появления отдельных навыков стали бы двусмысленными.
var dropAliases = map[string][]string{
	"backend": {"java"},
	"infosec": {"пентест", "ctf"},
}

func baseSkills(path string) ([]domain.Skill, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var demo struct {
		Skills []domain.Skill `json:"skills"`
	}
	if err := json.Unmarshal(raw, &demo); err != nil {
		return nil, err
	}
	out := demo.Skills
	for i := range out {
		drop := dropAliases[out[i].ID]
		var keep []string
		for _, a := range out[i].Aliases {
			if !contains(drop, a) {
				keep = append(keep, a)
			}
		}
		out[i].Aliases = keep
	}
	return append(out, extraSkills...), nil
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// Шаблоны распознавания навыков в тексте требований и описаниях материалов.
// Пишутся по основам слов: тексты партнёра русские, с падежами.
var hardPatterns = map[string]string{
	"python":              `python|pandas|numpy|django|fastapi|flask|pytest|pep 8`,
	"sql":                 `\bsql\b|select|\bjoin\b|postgresql|oracle|ms sql|hiveql|субд|реляционн`,
	"excel":               `excel|google sheets|сводн(ые|ых) таблиц|финансовые функции`,
	"vba":                 `\bvba\b|макрос`,
	"statistics":          `статистик|теори[ия] вероятност|матстат|a/b[- ]тест`,
	"ml":                  `машинн(ого|ое) обучени|\bml\b|scikit|pytorch|tensorflow|глубок(ого|ое) обучени|нейросет|нейронн|компьютерн(ого|ое) зрени|opencv|классификац|кластеризац`,
	"data_viz":            `tableau|power bi|superset|визуализац|дашборд|matplotlib|qlik|datalens`,
	"javascript":          `javascript|\bjs\b|node\.js|typescript|html|css|\bdom\b`,
	"react":               `react|vue|angular`,
	"backend":             `spring|django|fastapi|flask|rest api|rest/soap|микросервис|бэкенд|backend`,
	"java":                `\bjava\b|kotlin|spring|junit|maven|gradle`,
	"git":                 `\bgit\b|github|gitlab|контроля версий`,
	"testing":             `теори[ия] тестирования|тест-кейс|чек-лист|баг-репорт|тест-дизайн|unit-тест|нагрузочн(ого|ое) тестирован|jmeter|gatling|testrail|postman`,
	"linux":               `linux|\bbash\b|командн(ая|ой) строк|kali`,
	"networks":            `tcp/ip|\bdns\b|сетев(ых|ые) (протокол|технолог)|\bosi\b|сетевой трафик|сетевого трафика`,
	"infosec":             `информационн(ой|ая) безопасн|кибербезопасн|siem|ids/ips|файрвол|криптограф|owasp|\bsoc\b|инцидент|\bioc\b|mitre|уязвимост|шифрован|разграничения доступа|мошенни`,
	"pentest":             `проникновени|пентест|kali|burp|metasploit|nmap|nikto|\bctf\b|эксплуатац`,
	"devops":              `docker|ci/cd|kubernetes|zabbix|prometheus|grafana|jenkins|gitlab ci|devops|систем(ами|ы) мониторинга|контейнеризац`,
	"bigdata":             `hadoop|spark|\betl\b|\belt\b|big data|облачн(ых|ые) платформ|aws|gcp|azure|витрин`,
	"cpp":                 `c\+\+|c/c\+\+|cuda|opencl`,
	"embedded":            `микроконтроллер|rtos|uart|\bspi\b|i2c|даташит|отладчик|пайк|электронн(ыми|ых) компонент|электрические схемы`,
	"robotics":            `\bros\b|ros2|кинематик|манипулятор|\bcad\b|solidworks|компас-3d|робот`,
	"android":             `android|jetpack|kotlin`,
	"ios":                 `\bios\b|swift|uikit|app store|cocoapods`,
	"figma":               `figma`,
	"ux_research":         `ux-исследован|custdev|юзабилити|\bcjm\b|\bux\b`,
	"ui_design":           `интерактивные прототипы|композиц|типографик|теори[ия] цвета|ui-компонент|макет`,
	"graphic_design":      `photoshop|illustrator|indesign|adobe|after effects|препресс|canva|графическ(ими|ий) редактор`,
	"copywriting":         `копирайт|\bseo\b|ton of voice|продающих текстов|контент-план|орфографи|стилистик`,
	"smm":                 `\bsmm\b|таргетированн|ведени[ея] соцсетей|продвижени[ея] в соцсетях`,
	"marketing_analytics": `веб-аналитик|яндекс\.метрик|google analytics|воронк|контекстн(ая|ой) реклам|4p|\bstp\b`,
	"product_management":  `управлени[ея] продукт|продуктов(ой|ая) разработк|product manag|продакт`,
	"project_management":  `agile|scrum|waterfall|\bjira\b|проектн(ого|ым) управлени|sdlc|жизненного цикла (разработки )?по`,
	"finance_basics":      `финансов(ых|ую|ая|ой) (рынк|отчетност|отчётност|грамотност)|корпоративн(ых|ые) финанс|npv|irr|\broi\b|бюджет|инвестиц|налог|финанс`,
	"accounting":          `бухгалтер|отчетност|отчётност|рсбу|мсфо|1с\b|офр\b|оддс|\berp\b`,
	"financial_markets":   `финансов(ых|ые) рынк|трейд|деривативы|технического и фундаментального|bloomberg|бэктест|облигаци|ценн(ые|ых) бумаг|бирж`,
	"risk_management":     `риск-менеджмент|кредитоспособ|кредитовани|нормативн(ой|ая) баз(ы|а) цб|кредитн(ая|ой) истори|риск`,
	"hr_recruiting":       `скрининг|подбор|онбординг|кадров|трудового законодательства|каналов поиска кандидатов|собеседован|рекрутинг`,
	"sales":               `\bcrm\b|crm-систем|продаж|коммерческ(их|ие) предложени|клиентск(ой|ую) баз`,
	"law":                 `отраслей права|правов|консультантплюс|гарант|корпоративного права|compliance|комплаенс|законодательств|юридическ`,
	"business_analysis":   `user stor|use case|\bbpmn\b|as is|бизнес-процесс|бизнес-анализ|бизнес-модел|стратегическ(ого|ий) анализ|видов требований|бизнес-требовани`,
	"system_analysis":     `\buml\b|swagger|openapi|rest/soap|json/xml|архитектурн(ых|ые) стил|sequence`,
	"english":             `английск`,
	"video_editing":       `видеомонтаж|монтаж видео|premiere|davinci`,
	"teaching":            `наставничеств|менторств|педагог|преподава`,
	"game_design":         `геймдизайн|game design|unity|unreal`,
}

var softPatterns = map[string]string{
	"communication":       `коммуникатив|коммуникабел|грамотн(ая|ой) устн|располагать к себе|формулировать мысли|делов(ая|ой) переписк`,
	"teamwork":            `в команде|командн|сотрудничеств`,
	"critical_thinking":   `аналитическ|логическ|критическ|системн(ое|ым) мышлени|исследовательск|аргументир|глубокая аналитика`,
	"creativity":          `креатив|эстетическ|насмотренност|творческ`,
	"empathy":             `эмпати|эмоциональн(ого|ый) интеллект|тактичн`,
	"leadership":          `лидерск|проактивн|амбициозн|лидерств`,
	"time_management":     `многозадачн|организованн|дисциплин|усидчив|тайм-менеджмент|самоорганизац`,
	"stress_resistance":   `стрессоустойчив|эмоциональн(ая|ой) устойчив|стресс|выгорани`,
	"attention_to_detail": `внимательн|внимани[ея] к детал|дотошн|внимание к ux`,
	"adaptability":        `неопредел[её]нност|обучаем|быстро принимать|любознательн|гибкост`,
	"negotiation":         `переговор`,
	"presentation":        `презентац|публичн(ые|ых) выступлен|выступлени`,
	"client_focus":        `клиентоориент|клиентоцентрич|клиентск(ий|ого) опыт`,
	"responsibility":      `ответственн|ориентац(ия|ии) на результат|нацеленност|конфиденциальн|этичност|\bnda\b|чистого кода|качеств(у|а) кода`,
}

type matcher struct {
	id string
	re *regexp.Regexp
}

func compile(m map[string]string) []matcher {
	var out []matcher
	for id, p := range m {
		out = append(out, matcher{id, regexp.MustCompile(`(?i)` + p)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

var (
	hardRE = compile(hardPatterns)
	softRE = compile(softPatterns)
	cefrRE = regexp.MustCompile(`\b([ABC][12])\b`)
	strong = regexp.MustCompile(`(?i)уверенн|продвинут|свободн|глубок(ое|ие) (знани|понимани)|отличн`)
	weak   = regexp.MustCompile(`(?i)базов|основ|понимани|прост(ых|ые)|на уровне чтения|умение читать`)
)

// fragmentLevel — какой уровень (1..3) требует фраза: «уверенное знание» → 3, «базовое понимание» → 1.
func fragmentLevel(f string) float64 {
	switch {
	case strong.MatchString(f):
		return 3
	case weak.MatchString(f):
		return 1
	default:
		return 2
	}
}

func hardSkills(text string) []domain.RequiredSkill {
	best := map[string]float64{}
	for _, frag := range regexp.MustCompile(`[;.]`).Split(text, -1) {
		lvl := fragmentLevel(frag)
		for _, m := range hardRE {
			if m.id == "english" {
				continue
			}
			if m.re.MatchString(frag) && lvl > best[m.id] {
				best[m.id] = lvl
			}
		}
	}
	var out []domain.RequiredSkill
	for id, lvl := range best {
		w := map[float64]float64{3: 1, 2: 0.8, 1: 0.5}[lvl]
		out = append(out, domain.RequiredSkill{Skill: id, Level: lvl, Weight: w})
	}
	return out
}

func softSkills(text string) []domain.RequiredSkill {
	var out []domain.RequiredSkill
	for _, m := range softRE {
		if m.re.MatchString(text) {
			out = append(out, domain.RequiredSkill{Skill: m.id, Level: 2, Weight: 0.6})
		}
	}
	return out
}

// englishSkill: «Английский — B2 (Upper-Intermediate)» → уровень 3 с весом 0.6.
func englishSkill(text string) *domain.RequiredSkill {
	m := cefrRE.FindStringSubmatch(text)
	if m == nil {
		return nil
	}
	lvl := map[string]float64{"A1": 1, "A2": 1, "B1": 2, "B2": 3, "C1": 4, "C2": 5}[m[1]]
	w := 0.4
	if lvl >= 3 {
		w = 0.6
	}
	return &domain.RequiredSkill{Skill: "english", Level: lvl, Weight: w}
}

// ---------- должностные профили ----------

type profile struct {
	Title, Education, Experience, Hard, Soft, Languages, Duties string
}

var headRE = regexp.MustCompile(`^(\d{1,2}):\s*(.+)$`)

func splitProfiles(paras []string) []profile {
	var out []profile
	var cur *profile
	field := ""
	for _, p := range paras {
		if m := headRE.FindStringSubmatch(p); m != nil && !strings.Contains(p, "Образование") {
			out = append(out, profile{Title: strings.TrimSpace(m[2])})
			cur = &out[len(out)-1]
			field = ""
			continue
		}
		if cur == nil {
			continue
		}
		// внутри абзаца могут идти «Знания и навыки: Hard: … Soft: …» без переносов
		rest := p
		for rest != "" {
			label, body, next := nextLabel(rest)
			if label != "" {
				field = label
			}
			appendField(cur, field, body)
			rest = next
		}
	}
	return out
}

var labels = []struct{ prefix, field string }{
	{"Образование:", "edu"}, {"Опыт работы общий:", "exp"}, {"Опыт работы:", "exp"}, {"Опыт профильный:", "exp"},
	{"Опыт руководства:", "exp"}, {"Знания и навыки:", ""}, {"Hard:", "hard"}, {"Soft:", "soft"},
	{"Знание языков:", "lang"}, {"Должностные обязанности:", "duties"},
}

// nextLabel отрезает от начала s метку поля (если есть) и текст до следующей метки.
func nextLabel(s string) (field, body, rest string) {
	s = strings.TrimSpace(s)
	// меток подряд может быть несколько: «Знания и навыки: Hard: …»
	for stripped := true; stripped; {
		stripped = false
		for _, l := range labels {
			if strings.HasPrefix(s, l.prefix) {
				s = strings.TrimSpace(strings.TrimPrefix(s, l.prefix))
				field = l.field
				if field == "" {
					field = "skills"
				}
				stripped = true
				break
			}
		}
	}
	cut := len(s)
	for _, l := range labels {
		if i := strings.Index(s, " "+l.prefix); i >= 0 && i < cut {
			cut = i
		}
	}
	return field, strings.TrimSpace(s[:cut]), s[cut:]
}

func appendField(p *profile, field, text string) {
	if text == "" {
		return
	}
	add := func(dst *string) {
		if *dst != "" {
			*dst += " "
		}
		*dst += text
	}
	switch field {
	case "edu":
		add(&p.Education)
	case "exp":
		add(&p.Experience)
	case "hard", "skills":
		add(&p.Hard)
	case "soft":
		add(&p.Soft)
	case "lang":
		add(&p.Languages)
	case "duties":
		add(&p.Duties)
	}
}

func normTitle(s string) string {
	s = strings.ReplaceAll(strings.ToLower(s), "ё", "е")
	return strings.Join(strings.Fields(s), " ")
}

func buildRole(p profile, m meta) (domain.JobRole, service.ImportVacancy) {
	req := hardSkills(p.Hard)
	req = append(req, softSkills(p.Soft)...)
	if e := englishSkill(p.Languages); e != nil {
		req = append(req, *e)
	}
	sort.Slice(req, func(i, j int) bool {
		if req[i].Weight != req[j].Weight {
			return req[i].Weight > req[j].Weight
		}
		return req[i].Skill < req[j].Skill
	})
	duties := strings.TrimSuffix(strings.TrimSpace(p.Duties), ".")
	parts := strings.Split(duties, ";")
	short := strings.TrimSpace(parts[0])
	if len(parts) > 1 {
		short += "; " + strings.TrimSpace(parts[1])
	}
	title := strings.Replace(p.Title, "Стажер", "Стажёр", 1)
	role := domain.JobRole{
		ExternalID:  "sber-r-" + m.Slug,
		Title:       title,
		Area:        m.Area,
		Description: fmt.Sprintf("Стажировка в Сбере, блок «%s». %s.", m.Block, upperFirst(short)),
		DayInLife:   "Чем занимается стажёр: " + lowerFirst(duties) + ".",
		Skills:      req,
		Tags:        m.Tags,
		Values:      m.Values,
		Outlook:     "Требования к образованию: " + lowerFirst(strings.TrimSuffix(p.Education, ".")) + ".",
		EntryLevel:  "Стажировка. " + firstSentence(p.Experience),
	}
	vac := service.ImportVacancy{}
	vac.ExternalID = "sber-v-" + m.Slug
	vac.Title = title
	vac.Company = "Сбер"
	vac.RoleExternalID = role.ExternalID
	vac.Level = "internship"
	vac.Description = "Обязанности: " + lowerFirst(duties) + ". Опыт: " + lowerFirst(p.Experience)
	vac.Skills = req
	return role, vac
}

func firstSentence(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, ". "); i > 0 {
		return s[:i+1]
	}
	return s
}

func upperFirst(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

func lowerFirst(s string) string {
	r := []rune(s)
	if len(r) < 2 {
		return s
	}
	// аббревиатуры («SQL-запросов», «ETL») не трогаем
	if strings.ToUpper(string(r[1])) == string(r[1]) && strings.ToLower(string(r[1])) != string(r[1]) {
		return s
	}
	return strings.ToLower(string(r[0])) + string(r[1:])
}

// ---------- контент раздела «Развитие» ----------

var kinds = map[string]string{"статья": "article", "видео": "video", "аудио": "audio"}

func buildContent(rows [][]string) ([]domain.Course, int, error) {
	// первые три строки — заголовки на английском, русском и технические имена полей
	start := -1
	for i, r := range rows {
		if len(r) >= 2 && strings.TrimSpace(r[0]) == "name" && strings.TrimSpace(r[1]) == "type" {
			start = i + 1
			break
		}
	}
	if start < 0 {
		return nil, 0, fmt.Errorf("контент: не найдена строка заголовков name/type")
	}
	var out []domain.Course
	seen := map[string]int{}
	tagged := 0
	for _, r := range rows[start:] {
		for len(r) < 4 {
			r = append(r, "")
		}
		title := strings.Join(strings.Fields(r[0]), " ")
		if title == "" {
			continue
		}
		kind, ok := kinds[strings.ToLower(strings.TrimSpace(r[1]))]
		if !ok {
			return nil, 0, fmt.Errorf("контент %q: неизвестный тип %q", title, r[1])
		}
		desc := strings.Join(strings.Fields(r[2]), " ")
		short := strings.Join(strings.Fields(r[3]), " ")
		sum := sha1.Sum([]byte(title))
		id := "sber-c-" + hex.EncodeToString(sum[:5])
		seen[id]++
		if seen[id] > 1 {
			id = fmt.Sprintf("%s-%d", id, seen[id])
		}
		c := domain.Course{
			ExternalID:    id,
			Title:         title,
			Description:   firstNonEmpty(short, desc),
			Provider:      "Пульс · раздел «Развитие»",
			Format:        "online",
			Kind:          kind,
			Level:         "beginner",
			DurationHours: 1,
			Skills:        contentSkills(title, short, desc),
		}
		if short != "" && desc != "" && desc != short {
			c.Description = short + " " + desc
		}
		if c.Skills == nil {
			c.Skills = []domain.CourseSkill{}
		}
		if len(c.Skills) > 0 {
			tagged++
		}
		out = append(out, c)
	}
	return out, tagged, nil
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

// contentSkills: навык засчитывается материалу, если он есть в названии или дважды в описании
// (мягкий навык — только если он есть в названии).
// До трёх навыков, сильнейшие первыми; gain 1 — один материал поднимает навык на ступень.
func contentSkills(title, short, desc string) []domain.CourseSkill {
	type sc struct {
		id    string
		score int
	}
	var all []sc
	for si, set := range [][]matcher{hardRE, softRE} {
		for _, m := range set {
			inTitle := len(m.re.FindAllStringIndex(title, -1))
			s := 2*inTitle + len(m.re.FindAllStringIndex(short+" "+desc, -1))
			// мягкие навыки упоминаются в описаниях мимоходом — засчитываем их только по названию
			if si == 1 && inTitle == 0 {
				continue
			}
			if s >= 2 {
				all = append(all, sc{m.id, s})
			}
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].score != all[j].score {
			return all[i].score > all[j].score
		}
		return all[i].id < all[j].id
	})
	var out []domain.CourseSkill
	for i, s := range all {
		if i == 3 {
			break
		}
		out = append(out, domain.CourseSkill{Skill: s.id, Gain: 1})
	}
	return out
}
