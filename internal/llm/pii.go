package llm

import "regexp"

// Персональные данные не передаются во внешнюю модель (требование кейса). Профиль в промпте
// и так строится без ФИО и почты, а свободный текст студента может их содержать — поэтому
// перед каждым запросом к модели (любой провайдер, любая задача) контакты и номера документов
// заменяются метками. В базе платформы сообщения хранятся как есть.
var piiRules = []struct {
	re   *regexp.Regexp
	mask string
}{
	{regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`), "[почта]"},
	{regexp.MustCompile(`(?i)(https?://)?(t\.me|vk\.com|vk\.ru|ok\.ru|instagram\.com|facebook\.com)/[A-Za-z0-9_.\-]+`), "[ссылка на профиль]"},
	{regexp.MustCompile(`(^|[\s(,:;])@[A-Za-z][A-Za-z0-9_]{4,31}\b`), "$1[ник]"},
	{regexp.MustCompile(`\b\d{3}-\d{3}-\d{3}[ -]\d{2}\b`), "[СНИЛС]"},
	{regexp.MustCompile(`\b(?:\d{4}[ -]?){3}\d{4}\b`), "[номер карты]"},
	{regexp.MustCompile(`(\+7|\b8)[\s\-(]*\d{3}[\s\-)]*\d{3}[\s\-]*\d{2}[\s\-]*\d{2}\b`), "[телефон]"},
	{regexp.MustCompile(`(?i)(паспорт\S*\s*(серия\s*)?)\d{2}\s?\d{2}\s*(№\s*)?\d{6}\b`), "$1[паспорт]"},
	{regexp.MustCompile(`(?i)(инн\s*:?\s*)\d{10,12}\b`), "$1[ИНН]"},
	// приветствие по имени («Привет, Анна!») — имя в модель не передаём
	{regexp.MustCompile(`^(Привет|Здравствуй|Здравствуйте|Добрый день)\s*,\s*[^!.,\n]{1,40}([!.,])`), "$1$2"},
}

// MaskPII заменяет в тексте контакты и номера документов метками.
func MaskPII(s string) string {
	for _, r := range piiRules {
		s = r.re.ReplaceAllString(s, r.mask)
	}
	return s
}

// ScrubRequest — копия запроса без персональных данных в контексте и сообщениях.
func ScrubRequest(req Request) Request {
	req.SystemDynamic = MaskPII(req.SystemDynamic)
	msgs := make([]Message, len(req.Messages))
	for i, m := range req.Messages {
		m.Content = MaskPII(m.Content)
		msgs[i] = m
	}
	req.Messages = msgs
	return req
}
