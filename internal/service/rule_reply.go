package service

import (
	"fmt"
	"strings"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
)

// Банк вопросов по незаполненным полям профиля: так даже офлайн-режим ведёт осмысленную беседу.
var focusQuestions = map[string]string{
	"направление обучения": "На каком направлении ты учишься и как тебе там — скорее «моё» или пока не уверен?",
	"курс": "На каком ты сейчас курсе? Это поможет подобрать реалистичный первый шаг — стажировку или учебный проект.",
	"интересы (что увлекает)":                "Вспомни момент, когда ты так увлёкся делом, что потерял счёт времени. Чем ты тогда занимался?",
	"что важно в работе":                     "Представь свою работу мечты через три года. Что в ней самое важное: доход, свобода, польза людям, творчество, стабильность?",
	"навыки и опыт":                          "Что у тебя уже неплохо получается — может, что-то хвалили преподаватели или друзья просят помочь именно с этим?",
	"цели на ближайший год":                  "Чего бы тебе хотелось достичь за ближайший год — первая стажировка, понять направление, собрать портфолио?",
	"сколько времени готов уделять развитию": "Сколько часов в неделю ты реально готов уделять развитию помимо учёбы?",
	"предпочтительный формат обучения":       "Как тебе удобнее учиться — онлайн в своём темпе или вживую, с группой и преподавателем?",
	"результаты теста на мягкие навыки":      "Хочешь, пройдём мини-тест на мягкие навыки прямо здесь? Это 8 коротких рабочих ситуаций, минут пять, — и я точнее подберу роли. Напиши «давай тест». А если сейчас не хочется, расскажи: тебе легче работать одному или в команде?",
}

var roleplaySituations = []string{
	"Тут приходит сообщение от руководителя: срок по задаче сдвигается на два дня раньше. Что сделаешь первым делом?",
	"Коллега из соседней команды просит срочно помочь, но у тебя своя горящая задача. Как поступишь?",
	"На встрече заказчик говорит, что результат «не совсем то, что хотелось», но не может объяснить, что именно. Как будешь выяснять?",
	"Вторая половина дня — рутинная работа: нужно аккуратно доделать то, что начали утром. Как ты обычно справляешься с монотонными задачами?",
}

func (s *Service) ruleReply(cat *matching.Catalog, p *domain.StudentProfile, cs *domain.ChatSession, ranked []matching.RoleMatch, ex Extraction, text string) (string, string) {
	if cs.Mode == domain.ModeRoleplay {
		return s.ruleRoleplay(cat, cs, text), ""
	}
	var b strings.Builder
	// 1. Отражение — показать, что услышали
	switch {
	case ex.Safety == "distress":
		// при стрессе карьерные вопросы откладываем: только поддержка и приглашение рассказать
		return "Слышу, что тебе сейчас непросто, и это правда важно. Давай не будем торопиться с выбором профессии — сначала о тебе. " +
			"Хочешь рассказать, что сейчас происходит? Я выслушаю, а к планам можно вернуться, когда будет больше сил.", ""
	case ex.Mood == "uncertain":
		b.WriteString("Сомневаться и не знать ответа — абсолютно нормально: выбор профессии редко бывает прямой линией. ")
	case len(ex.Interests) > 0:
		fmt.Fprintf(&b, "Звучит так, будто тебя по-настоящему цепляет %s — это хорошая опора для выбора. ", strings.Join(ex.Interests, " и "))
	case len(ex.Values) > 0:
		fmt.Fprintf(&b, "Понимаю, для тебя важно: %s. Это стоит учитывать с самого начала. ", strings.Join(ex.Values, ", "))
	case len(ex.DislikedRoles) > 0:
		b.WriteString("Спасибо за честность — понимать, что не подходит, так же ценно, как найти своё. ")
	default:
		b.WriteString("Спасибо, что делишься. ")
	}

	// 2. Следующий шаг беседы в зависимости от этапа
	missing := p.Missing
	interestsKnown := len(p.Interests)+len(ex.Interests) >= 2
	valuesKnown := len(p.Values)+len(ex.Values) >= 1
	if ex.ReadyForPlans || (interestsKnown && valuesKnown && cs.State.Turns >= 4) {
		b.WriteString("Мне кажется, я уже достаточно о тебе знаю, чтобы предложить несколько путей. ")
		if len(ranked) >= 2 {
			fmt.Fprintf(&b, "Сейчас сильнее всего выглядят роли «%s» и «%s». ", ranked[0].Title, ranked[1].Title)
		}
		b.WriteString("Нажми «Собрать траектории» — я подберу 2–3 варианта с конкретными курсами, встречами с экспертами и стажировками платформы. Или можем сначала «примерить» одну из ролей в симуляции.")
		return b.String(), "offer_plans"
	}
	asked := func(key string) bool { return contains(cs.State.OpenQuestions, key) }
	if interestsKnown && valuesKnown && len(ranked) > 0 {
		var top *matching.RoleMatch
		for i := range ranked {
			m := &ranked[i]
			if !contains(cs.State.DiscussedRoles, m.RoleID) && !contains(p.DislikedRole, m.RoleID) && !asked("role:"+m.RoleID) {
				top = m
				break
			}
		}
		if top != nil {
			day := top.Role.DayInLife
			if day == "" {
				day = top.Role.Description
			}
			fmt.Fprintf(&b, "Судя по тому, что ты рассказал, тебе может подойти роль «%s». %s Как тебе такой день — что откликается, а что смущает?", top.Title, truncate(day, 280))
			return b.String(), "role:" + top.RoleID
		}
	}
	// студент ушёл от прошлого вопроса — после отражения один раз к нему возвращаемся
	if t := pendingTopic(cs.State, p); t != "" && !contains(cs.State.Returned, t) {
		b.WriteString("Вернусь к тому, о чём спрашивал: " + lowerFirstRune(focusQuestions[t]))
		return b.String(), t
	}
	for _, m := range missing {
		q, ok := focusQuestions[m]
		if !ok || asked(m) {
			continue
		}
		if m == "интересы (что увлекает)" && len(ex.Interests) > 0 {
			if asked("interests_more") {
				continue
			}
			b.WriteString("А что ещё, кроме этого, тебя увлекает или давно хочется попробовать?")
			return b.String(), "interests_more"
		}
		if m == "что важно в работе" && len(ex.Values) > 0 {
			continue
		}
		b.WriteString(q)
		return b.String(), m
	}
	if !asked("future") {
		b.WriteString("Расскажи, какой результат своей работы ты хотел бы видеть через пару лет?")
		return b.String(), "future"
	}
	b.WriteString("Хочешь, я соберу для тебя 2–3 траектории по тому, что уже знаю? Или можем «примерить» одну из ролей в симуляции рабочего дня.")
	return b.String(), "offer_plans"
}

func (s *Service) ruleRoleplay(cat *matching.Catalog, cs *domain.ChatSession, text string) string {
	r := cat.Role(cs.RoleID)
	if r == nil {
		return "Давай продолжим: что бы ты хотел узнать об этой профессии?"
	}
	turn := cs.State.Turns
	if turn == 0 {
		return fmt.Sprintf("Отлично, начинаем! Я работаю как %s. %s Первая задача дня: %s",
			strings.ToLower(r.Title), truncate(r.DayInLife, 300), roleplaySituations[0])
	}
	if turn >= 4 || strings.Contains(strings.ToLower(text), "итог") {
		var names []string
		for i, rs := range r.Skills {
			if i == 4 {
				break
			}
			names = append(names, cat.SkillName(rs.Skill))
		}
		return fmt.Sprintf("Выхожу из роли — давай подведём итог. Ты прошёл несколько типичных ситуаций роли «%s». В этой работе ключевые навыки — %s. "+
			"Честно ответь себе: какие моменты дня тебя увлекли, а какие захотелось пропустить? Откликается ли тебе эта роль?", r.Title, strings.Join(names, ", "))
	}
	return "Интересное решение — в реальной работе так часто и поступают, главное — проговаривать договорённости вслух. " + roleplaySituations[turn%len(roleplaySituations)]
}
