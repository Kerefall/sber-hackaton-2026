// Package softskills — мини-тест мягких навыков из ситуационных вопросов (situational judgement test),
// который проходится прямо в диалоге. Правильных ответов нет: каждый вариант отражает стиль поведения
// и даёт баллы 0..3 нескольким навыкам справочника.
package softskills

// Option — вариант ответа. Points — вклад в навыки справочника (id → 0..3).
type Option struct {
	Key    string
	Text   string
	Points map[string]float64
}

type Question struct {
	ID        string
	Situation string
	Options   []Option
}

// Id навыков совпадают со справочником каталога (internal/seed/catalog.json).
const (
	Communication = "communication"
	Teamwork      = "teamwork"
	Critical      = "critical_thinking"
	Creativity    = "creativity"
	Empathy       = "empathy"
	Leadership    = "leadership"
	TimeMgmt      = "time_management"
	Stress        = "stress_resistance"
	Detail        = "attention_to_detail"
	Adaptability  = "adaptability"
	Negotiation   = "negotiation"
	Presentation  = "presentation"
)

type pts = map[string]float64

// Bank — ситуации из учёбы, проектов и подработки, понятные студенту любого направления.
var Bank = []Question{
	{ID: "team_conflict", Situation: "Учебный проект, до сдачи неделя. Двое из команды спорят, как делать главную часть, и работа встала.",
		Options: []Option{
			{"A", "Выслушаю обоих, найду, в чём они согласны, и предложу компромисс", pts{Teamwork: 3, Empathy: 2, Negotiation: 3, Leadership: 1}},
			{"B", "Предложу решить голосованием команды прямо сегодня, чтобы не терять время", pts{Leadership: 2, TimeMgmt: 2, Teamwork: 1, Negotiation: 1}},
			{"C", "Возьму спорную часть на себя и сделаю так, как считаю правильным", pts{TimeMgmt: 1, Stress: 1}},
			{"D", "Попрошу каждого за вечер расписать плюсы и минусы своего варианта и сравню по фактам", pts{Critical: 3, Leadership: 1, Negotiation: 1, Communication: 1}},
		}},
	{ID: "deadline_pile", Situation: "На одной неделе три дедлайна, а ещё смены на подработке.",
		Options: []Option{
			{"A", "Распишу задачи по дням с запасом и начну с самой срочной и крупной", pts{TimeMgmt: 3, Detail: 1, Stress: 1}},
			{"B", "Напишу преподавателю, объясню ситуацию и попрошу перенести один срок", pts{Communication: 2, Negotiation: 2, Adaptability: 1, TimeMgmt: 1}},
			{"C", "Буду работать по ночам — главное успеть всё", pts{Stress: 1}},
			{"D", "Решу, что важнее, и менее важное сделаю «достаточно хорошо», без перфекционизма", pts{Critical: 2, TimeMgmt: 2, Adaptability: 1}},
		}},
	{ID: "presentation_fail", Situation: "Ты выходишь защищать проект, а проектор не работает и слайды показать нельзя.",
		Options: []Option{
			{"A", "Расскажу по памяти и нарисую главную схему на доске", pts{Adaptability: 3, Presentation: 3, Stress: 2, Creativity: 1}},
			{"B", "Попрошу перенести выступление в конец пары, пока чиню технику", pts{Stress: 1, Adaptability: 1, TimeMgmt: 1}},
			{"C", "Скину слайды в общий чат и буду рассказывать, пока все смотрят с телефонов", pts{Adaptability: 2, Creativity: 2, Presentation: 1}},
			{"D", "Попрошу выступить того из команды, кто лучше импровизирует", pts{Teamwork: 1}},
		}},
	{ID: "data_error", Situation: "Перед отправкой отчёта заказчику замечаешь странную цифру: рост на 300% за неделю.",
		Options: []Option{
			{"A", "Перепроверю исходные данные и расчёты, прежде чем отправлять", pts{Detail: 3, Critical: 3}},
			{"B", "Отправлю, но выделю цифру и напишу, что она требует проверки", pts{Communication: 2, Detail: 1, TimeMgmt: 1}},
			{"C", "Отправлю как есть — считала формула, значит всё верно", pts{}},
			{"D", "Спрошу у того, кто собирал данные, не было ли сбоев", pts{Teamwork: 2, Critical: 1, Communication: 1, Detail: 1}},
		}},
	{ID: "friend_upset", Situation: "Одногруппник после проваленного экзамена резко отвечает всем в общем чате.",
		Options: []Option{
			{"A", "Напишу ему лично: «Вижу, что тяжело. Если хочешь — поговорим»", pts{Empathy: 3, Communication: 2}},
			{"B", "Отвечу в чате, что грубить не стоит", pts{Communication: 1, Leadership: 1}},
			{"C", "Не буду трогать — само пройдёт", pts{Stress: 1}},
			{"D", "Предложу всем вместе разобрать сложные задачи к пересдаче", pts{Leadership: 2, Teamwork: 2, Empathy: 1}},
		}},
	{ID: "new_tool", Situation: "На стажировке команда за неделю переходит на незнакомый тебе рабочий инструмент.",
		Options: []Option{
			{"A", "Пройду туториал в выходные и разберусь на практике", pts{Adaptability: 3, TimeMgmt: 1}},
			{"B", "Попрошу коллегу, который знает инструмент, показать основы за полчаса", pts{Communication: 1, Teamwork: 2, Adaptability: 2}},
			{"C", "Предложу команде собрать общую шпаргалку по инструменту", pts{Leadership: 2, Teamwork: 2, Creativity: 1, Adaptability: 1}},
			{"D", "Буду работать по-старому, пока это возможно", pts{}},
		}},
	{ID: "idea_rejected", Situation: "Твою идею для студенческого мероприятия отклонили без объяснений.",
		Options: []Option{
			{"A", "Спрошу, что именно не подошло, и доработаю идею", pts{Adaptability: 2, Communication: 2, Stress: 2, Critical: 1}},
			{"B", "Подготовлю короткую презентацию с аргументами и попробую ещё раз", pts{Presentation: 2, Negotiation: 3, Leadership: 1}},
			{"C", "Сразу предложу несколько других вариантов", pts{Creativity: 3, Adaptability: 2}},
			{"D", "Расстроюсь и в следующий раз не стану ничего предлагать", pts{}},
		}},
	{ID: "lead_group", Situation: "Прошла неделя нового проекта, но никто не берёт на себя организацию.",
		Options: []Option{
			{"A", "Возьму координацию: распределю задачи и назначу созвоны", pts{Leadership: 3, TimeMgmt: 2, Communication: 1}},
			{"B", "Предложу каждому выбрать роль по силам и заведу общую таблицу задач", pts{Leadership: 2, Teamwork: 3, Detail: 1}},
			{"C", "Хорошо сделаю свою часть, а организацию оставлю тем, кто хочет", pts{Detail: 1, TimeMgmt: 1}},
			{"D", "Напишу преподавателю, что команда буксует", pts{Communication: 1}},
		}},
	{ID: "customer_angry", Situation: "На подработке клиент резко жалуется на ошибку, в которой нет твоей вины.",
		Options: []Option{
			{"A", "Спокойно выслушаю, признаю неудобство и предложу, как это исправить", pts{Empathy: 2, Stress: 3, Communication: 2, Negotiation: 1}},
			{"B", "Объясню, что ошибся другой отдел", pts{Communication: 1}},
			{"C", "Позову старшего — пусть разбирается", pts{Teamwork: 1}},
			{"D", "Предложу небольшую компенсацию в рамках правил, чтобы сгладить ситуацию", pts{Negotiation: 3, Adaptability: 1, Empathy: 1}},
		}},
	{ID: "creative_brief", Situation: "За вечер нужно придумать название и концепцию студенческого подкаста.",
		Options: []Option{
			{"A", "Выпишу подряд 30 вариантов, не оценивая, потом выберу лучшие", pts{Creativity: 3, TimeMgmt: 1}},
			{"B", "Посмотрю, как называются популярные подкасты, и сделаю похоже", pts{Adaptability: 1, Critical: 1}},
			{"C", "Спрошу друзей, о чём им интересно слушать, и оттолкнусь от этого", pts{Empathy: 2, Communication: 2, Creativity: 1, Critical: 1}},
			{"D", "Соединю две неожиданные темы, которые обычно не встречаются вместе", pts{Creativity: 3, Critical: 1}},
		}},
	{ID: "final_check", Situation: "Через 10 минут текст объявления уходит на сайт университета, а проверить его просили тебя.",
		Options: []Option{
			{"A", "Медленно перечитаю ключевое: даты, суммы, имена, ссылки", pts{Detail: 3, TimeMgmt: 2, Critical: 1}},
			{"B", "Прогоню через проверку орфографии и отправлю", pts{TimeMgmt: 1, Detail: 1}},
			{"C", "Попрошу сдвинуть публикацию, чтобы проверить спокойно", pts{Detail: 2, Communication: 1, Negotiation: 1}},
			{"D", "Прочитаю текст вслух — так ошибки заметнее", pts{Detail: 2, Creativity: 1}},
		}},
	{ID: "negotiate_role", Situation: "На хакатоне тебе хочется заниматься дизайном, но команда записала тебя в тестировщики.",
		Options: []Option{
			{"A", "Предложу обмен: возьму часть тестирования, если смогу сделать прототип", pts{Negotiation: 3, Teamwork: 2, Adaptability: 1}},
			{"B", "Соглашусь — команде виднее", pts{Teamwork: 1, Adaptability: 1}},
			{"C", "Покажу свои прошлые макеты, чтобы аргументировать", pts{Presentation: 2, Negotiation: 2, Communication: 1}},
			{"D", "Молча займусь дизайном параллельно", pts{Creativity: 1}},
		}},
	{ID: "exam_stress", Situation: "До важного экзамена час, и ты понимаешь, что одна тема совсем не выучена.",
		Options: []Option{
			{"A", "Повторю то, что знаю хорошо, а по сложной теме пробегусь по главным идеям", pts{Stress: 3, Critical: 2, TimeMgmt: 2}},
			{"B", "Буду до последнего зубрить именно эту тему", pts{TimeMgmt: 1}},
			{"C", "Позвоню одногруппнику, чтобы он объяснил суть за 15 минут", pts{Communication: 2, Teamwork: 1, Adaptability: 2}},
			{"D", "Сначала успокоюсь — подышу, пройдусь, а на экзамене буду рассуждать логически", pts{Stress: 3, Critical: 1}},
		}},
	{ID: "explain_simply", Situation: "Бабушка спрашивает, чем ты занимаешься на учёбе, и ей правда интересно.",
		Options: []Option{
			{"A", "Подберу пример из её жизни и объясню через него", pts{Communication: 3, Empathy: 2, Creativity: 1, Presentation: 1}},
			{"B", "Расскажу научными словами, но медленно", pts{Communication: 1}},
			{"C", "Покажу на телефоне, как это выглядит в деле", pts{Presentation: 2, Creativity: 2, Adaptability: 1}},
			{"D", "Скажу, что это сложно и долго объяснять", pts{}},
		}},
}

// Tips — короткий совет по развитию навыка для итогов теста.
var Tips = map[string]string{
	Communication: "тренируйся объяснять сложное простыми словами — например, пересказывай тему лекции другу за 2 минуты",
	Teamwork:      "в следующем учебном проекте договоритесь о ролях и коротких созвонах раз в неделю",
	Critical:      "перед решением выписывай 2–3 альтернативы и факты «за» и «против» каждой",
	Creativity:    "попробуй правило «сначала количество»: 20 идей без оценки, потом выбор",
	Empathy:       "в разговоре чаще уточняй «правильно ли я понимаю, что…» — это помогает слышать другого",
	Leadership:    "начни с малого: возьми организацию одной встречи или мини-проекта",
	TimeMgmt:      "планируй неделю заранее и закладывай запас 20% на непредвиденное",
	Stress:        "заранее продумай план «Б» для важных событий — это снижает тревогу",
	Detail:        "заведи чек-лист проверки для типовых работ и проходи его перед сдачей",
	Adaptability:  "осваивай новый инструмент через маленькую практическую задачу, а не через теорию",
	Negotiation:   "перед просьбой подумай, что ты можешь предложить взамен",
	Presentation:  "выступай чаще в безопасной обстановке: на семинаре, в клубе, перед друзьями",
}

// QuestionByID возвращает вопрос банка или nil.
func QuestionByID(id string) *Question {
	for i := range Bank {
		if Bank[i].ID == id {
			return &Bank[i]
		}
	}
	return nil
}
