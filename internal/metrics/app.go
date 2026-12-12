package metrics

// Метрики приложения. Имена меток держим с малой кардинальностью: маршрут — это шаблон
// ServeMux («GET /api/v1/trajectories/{id}»), а не фактический путь с идентификаторами.
var (
	HTTPRequests = Default.Counter("pulse_http_requests_total", "HTTP-запросы по маршруту и статусу.", "route", "status")
	HTTPDuration = Default.Histogram("pulse_http_request_duration_seconds", "Длительность HTTP-запросов.", nil, "route")

	LLMRequests = Default.Counter("pulse_llm_requests_total", "Вызовы LLM по назначению и исходу (ok|error|timeout|empty|refusal).", "provider", "purpose", "outcome")
	LLMDuration = Default.Histogram("pulse_llm_request_duration_seconds", "Длительность вызовов LLM.", nil, "provider", "purpose")
	LLMTokens   = Default.Counter("pulse_llm_tokens_total", "Токены LLM (input|output).", "provider", "direction")

	ChatTurns           = Default.Counter("pulse_chat_turns_total", "Ходы диалога по типу (dialog|quiz|compare|vacancy) и источнику ответа (llm|rules).", "kind", "reply")
	Trajectories        = Default.Counter("pulse_trajectories_generated_total", "Сгенерированные наборы траекторий по источнику (llm|rules|mixed).", "source")
	RateLimited         = Default.Counter("pulse_rate_limited_total", "Отказы по лимитам (chat|generate|login).", "limiter")
	SafetyFlags         = Default.Counter("pulse_safety_flags_total", "Сработавшие флаги безопасности по категории.", "category")
	Notifications       = Default.Counter("pulse_notifications_total", "Созданные уведомления по типу.", "kind")
	EventSignups        = Default.Counter("pulse_event_signups_total", "Записи на мероприятия по результату (registered|waitlisted|cancelled|promoted).", "result")
	SkillChecks         = Default.Counter("pulse_skill_checks_total", "Завершённые проверки навыков по навыку и подтверждённому уровню (0..4).", "skill", "level")
	Feedback            = Default.Counter("pulse_feedback_total", "Оценки студентов по типу объекта и знаку.", "target", "sign")
	CatalogCSV          = Default.Counter("pulse_catalog_csv_imports_total", "Загрузки каталога из CSV по виду.", "kind")
	ExperimentExposures = Default.Counter("pulse_experiment_exposures_total", "Ответы и траектории, полученные в варианте A/B-эксперимента.", "experiment", "variant")
	Interviews          = Default.Counter("pulse_interviews_total", "Тренировочные собеседования (started|finished).", "event")
	InterviewAnswers    = Default.Counter("pulse_interview_answers_total", "Разобранные ответы тренажёра по баллу и источнику разбора.", "score", "source")
	Outcomes            = Default.Counter("pulse_outcomes_total", "Итоги студентов по виду (interview|internship|offer|job).", "kind")
	AccountActions      = Default.Counter("pulse_account_actions_total", "Выгрузка и удаление своих данных (export|delete).", "action")
	TelegramMessages    = Default.Counter("pulse_telegram_messages_total", "Доставка уведомлений в Telegram (sent|failed|blocked).", "result")
	TelegramLinks       = Default.Counter("pulse_telegram_links_total", "Привязка Telegram (linked|expired|unlinked).", "event")
)
