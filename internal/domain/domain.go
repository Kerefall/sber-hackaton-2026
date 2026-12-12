// Package domain содержит доменные сущности платформы «Пульс для студентов».
package domain

import (
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrNotFound     = errors.New("not found")
	ErrConflict     = errors.New("conflict")
	ErrForbidden    = errors.New("forbidden")
	ErrUnauthorized = errors.New("unauthorized")
	ErrValidation   = errors.New("validation error")
	ErrRateLimited  = errors.New("rate limited")
)

// ---------- Пользователи ----------

type UserRole string

const (
	RoleStudent   UserRole = "student"
	RoleCurator   UserRole = "curator"   // карьерный консультант: работает со студентами
	RoleMethodist UserRole = "methodist" // методист: каталог и задачи навыков, без доступа к данным студентов
	RoleAdmin     UserRole = "admin"
)

type User struct {
	ID           string    `json:"id"`
	Email        string    `json:"email"`
	PasswordHash string    `json:"-"`
	FullName     string    `json:"full_name"`
	Role         UserRole  `json:"role"`
	CreatedAt    time.Time `json:"created_at"`
}

// ---------- Навыки ----------

type SkillCategory string

const (
	SkillHard SkillCategory = "hard"
	SkillSoft SkillCategory = "soft"
)

// Skill — единый справочник навыков, к которому приводятся данные из разных систем.
type Skill struct {
	ID       string        `json:"id"` // slug, например "python"
	Name     string        `json:"name"`
	Category SkillCategory `json:"category"`
	Aliases  []string      `json:"aliases"`
}

// SkillLevel — навык с уровнем 0..5.
type SkillLevel struct {
	Skill  string  `json:"skill"`
	Level  float64 `json:"level"`
	Source string  `json:"source,omitempty"` // self | assessment | dialog | course
}

// ---------- Профиль студента ----------

type StudentProfile struct {
	UserID       string       `json:"user_id"`
	University   string       `json:"university"`
	Faculty      string       `json:"faculty"`
	Specialty    string       `json:"specialty"`
	CourseYear   int          `json:"course_year"`
	City         string       `json:"city"`
	About        string       `json:"about"`
	Goals        string       `json:"goals"`
	Skills       []SkillLevel `json:"skills"`
	Interests    []string     `json:"interests"`
	Values       []string     `json:"values"`      // что важно в работе: удалёнка, доход, творчество...
	Constraints  []string     `json:"constraints"` // ограничения: только онлайн, мало времени...
	Experience   []string     `json:"experience"`
	LikedRoles   []string     `json:"liked_roles"`    // id ролей, которые «откликнулись» в диалоге
	DislikedRole []string     `json:"disliked_roles"` // id ролей, которые не понравились
	PreferFormat string       `json:"prefer_format"`  // online | offline | any
	WeeklyHours  int          `json:"weekly_hours"`   // сколько часов в неделю готов учиться
	Completeness float64      `json:"completeness"`
	// Abilities — результаты тестов способностей платформы (logic / numeric); подгружаются по PersonId,
	// в профиле не хранятся.
	Abilities map[string]AbilityScore `json:"abilities,omitempty"`
	// Ratings — личные оценки студента (лайки/дизлайки); заполняется при подборе, в базе профиля не хранится.
	Ratings   *RatingPrefs `json:"-"`
	Missing   []string     `json:"missing"`
	UpdatedAt time.Time    `json:"updated_at"`
}

// ---------- Результаты тестов ----------

// AbilityScore — итог секции теста способностей: доля решённого и место в выборке партнёра.
type AbilityScore struct {
	Percent    float64 `json:"percent"`
	Percentile float64 `json:"percentile"` // -1, если норм нет
	Band       string  `json:"band"`       // high | medium | low
	Summary    string  `json:"summary"`
}

type Assessment struct {
	ID         string             `json:"id"`
	UserID     string             `json:"user_id"`
	Source     string             `json:"source"` // имя внешней системы
	Kind       string             `json:"kind"`   // soft_skills | riasec | motivation ...
	Scores     map[string]float64 `json:"scores"` // навык/шкала -> 0..100
	Summary    string             `json:"summary"`
	ExternalID string             `json:"external_id,omitempty"`
	TakenAt    time.Time          `json:"taken_at"`
	CreatedAt  time.Time          `json:"created_at"`
}

// ---------- Каталог ----------

type RequiredSkill struct {
	Skill  string  `json:"skill"`
	Level  float64 `json:"level"`  // требуемый уровень 1..5
	Weight float64 `json:"weight"` // важность 0..1
}

type JobRole struct {
	ID          string          `json:"id"`
	ExternalID  string          `json:"external_id,omitempty"`
	Title       string          `json:"title"`
	Area        string          `json:"area"` // направление: it, data, design, marketing...
	Description string          `json:"description"`
	DayInLife   string          `json:"day_in_life"`
	Skills      []RequiredSkill `json:"skills"`
	Tags        []string        `json:"tags"`   // интересы, с которыми связана роль
	Values      []string        `json:"values"` // какие ценности роль удовлетворяет
	SalaryFrom  int             `json:"salary_from"`
	SalaryTo    int             `json:"salary_to"`
	Outlook     string          `json:"outlook"` // перспективы рынка
	EntryLevel  string          `json:"entry_level"`
	CreatedAt   time.Time       `json:"created_at"`
}

type CourseSkill struct {
	Skill string  `json:"skill"`
	Gain  float64 `json:"gain"` // насколько поднимает уровень (0..5)
	Level float64 `json:"level"`
}

type Course struct {
	ID            string        `json:"id"`
	ExternalID    string        `json:"external_id,omitempty"`
	Title         string        `json:"title"`
	Description   string        `json:"description"`
	Provider      string        `json:"provider"`
	Format        string        `json:"format"` // online | offline | hybrid
	Kind          string        `json:"kind"`   // course | article | video | audio
	Level         string        `json:"level"`  // beginner | intermediate | advanced
	DurationHours int           `json:"duration_hours"`
	Skills        []CourseSkill `json:"skills"`
	URL           string        `json:"url"`
	Price         int           `json:"price"`
	StartsAt      *time.Time    `json:"starts_at,omitempty"`
	IsActive      bool          `json:"is_active"`
}

type Event struct {
	ID             string    `json:"id"`
	ExternalID     string    `json:"external_id,omitempty"`
	Title          string    `json:"title"`
	Kind           string    `json:"kind"` // masterclass | meetup | webinar | hackathon | excursion
	Description    string    `json:"description"`
	ExpertName     string    `json:"expert_name"`
	ExpertPosition string    `json:"expert_position"`
	StartsAt       time.Time `json:"starts_at"`
	DurationMin    int       `json:"duration_min"`
	Format         string    `json:"format"`
	Location       string    `json:"location"`
	Skills         []string  `json:"skills"`
	RoleIDs        []string  `json:"role_ids"`
	URL            string    `json:"url"`
	Capacity       int       `json:"capacity"`
}

type Vacancy struct {
	ID          string          `json:"id"`
	ExternalID  string          `json:"external_id,omitempty"`
	Title       string          `json:"title"`
	Company     string          `json:"company"`
	RoleID      string          `json:"role_id"`
	Level       string          `json:"level"` // internship | junior | trainee
	Description string          `json:"description"`
	Skills      []RequiredSkill `json:"skills"`
	City        string          `json:"city"`
	Format      string          `json:"format"`
	SalaryFrom  int             `json:"salary_from"`
	SalaryTo    int             `json:"salary_to"`
	URL         string          `json:"url"`
	IsActive    bool            `json:"is_active"`
	PublishedAt time.Time       `json:"published_at"`
}

// ---------- Диалог ----------

type SessionMode string

const (
	ModeExplore  SessionMode = "explore"  // свободная профориентационная беседа
	ModeRoleplay SessionMode = "roleplay" // «примерка» роли: симуляция рабочего дня
)

type DialogStage string

const (
	StageAcquaintance DialogStage = "acquaintance" // знакомство
	StageExploration  DialogStage = "exploration"  // исследование интересов и ценностей
	StageTryOn        DialogStage = "try_on"       // примерка ролей
	StageReady        DialogStage = "ready"        // достаточно данных для траекторий
	StageFollowUp     DialogStage = "follow_up"    // траектории выданы, сопровождение
)

type SessionState struct {
	Stage           DialogStage `json:"stage"`
	Turns           int         `json:"turns"`
	Mood            string      `json:"mood"`
	DiscussedRoles  []string    `json:"discussed_roles"`
	OpenQuestions   []string    `json:"open_questions"`
	NextFocus       string      `json:"next_focus"`
	ReadyForPlans   bool        `json:"ready_for_plans"`
	SafetyTriggered bool        `json:"safety_triggered"`
	Summary         string      `json:"summary"` // сжатая память о диалоге
	// Quiz — идущий мини-тест soft skills (nil — теста нет); QuizDone — тест в этой беседе пройден.
	Quiz     *QuizState `json:"quiz,omitempty"`
	QuizDone bool       `json:"quiz_done,omitempty"`
	// Interview — идущее в чате тренировочное собеседование (nil — нет).
	Interview *InterviewChatState `json:"interview,omitempty"`
	// Clarify — противоречия с прежними ответами, найденные в последней реплике (ассистент их уточняет).
	Clarify []Contradiction `json:"clarify,omitempty"`
	// PendingTopic — вопрос ассистента, на который студент ещё не ответил; Returned — темы, к которым
	// ассистент уже возвращался (возвращается один раз, без навязчивости).
	PendingTopic string   `json:"pending_topic,omitempty"`
	Returned     []string `json:"returned,omitempty"`
}

// Contradiction — расхождение новой реплики с тем, что студент говорил раньше.
type Contradiction struct {
	Topic  string `json:"topic"`
	Before string `json:"before"`
	Now    string `json:"now"`
}

// InterviewChatState — собеседование тренажёра, которое идёт прямо в беседе.
type InterviewChatState struct {
	ID        string `json:"id"`
	RoleTitle string `json:"role_title"`
}

// QuizState — прогресс мини-теста soft skills внутри беседы.
type QuizState struct {
	Questions []string     `json:"questions"`
	Orders    []string     `json:"orders"` // порядок вариантов: показанная A = исходный Orders[i][0]
	Index     int          `json:"index"`  // текущий вопрос (с 0)
	Answers   []QuizAnswer `json:"answers"`
	Unclear   int          `json:"unclear"` // сколько раз подряд ответ не удалось сопоставить
	StartedAt time.Time    `json:"started_at"`
}

type QuizAnswer struct {
	Question string `json:"question"`
	Option   string `json:"option,omitempty"` // исходный ключ; пусто — пропущен
	Via      string `json:"via"`              // letter (буква или кнопка) | llm | similarity | skip
}

type ChatSession struct {
	ID        string       `json:"id"`
	UserID    string       `json:"user_id"`
	Mode      SessionMode  `json:"mode"`
	RoleID    string       `json:"role_id,omitempty"`
	Title     string       `json:"title"`
	State     SessionState `json:"state"`
	Status    string       `json:"status"` // active | closed
	CreatedAt time.Time    `json:"created_at"`
	UpdatedAt time.Time    `json:"updated_at"`
}

type ChatMessage struct {
	ID        string         `json:"id"`
	SessionID string         `json:"session_id"`
	Role      string         `json:"role"` // user | assistant
	Content   string         `json:"content"`
	Meta      map[string]any `json:"meta,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
}

// ---------- Траектории ----------

type TrajectoryKind string

const (
	TrajectoryNearest     TrajectoryKind = "nearest"     // ближайшая к текущему профилю
	TrajectoryGrowth      TrajectoryKind = "growth"      // амбициозная, с ростом
	TrajectoryAlternative TrajectoryKind = "alternative" // альтернативное направление
)

type Trajectory struct {
	ID         string             `json:"id"`
	UserID     string             `json:"user_id"`
	SessionID  string             `json:"session_id,omitempty"`
	RoleID     string             `json:"role_id"`
	RoleTitle  string             `json:"role_title"`
	Kind       TrajectoryKind     `json:"kind"`
	Title      string             `json:"title"`
	Summary    string             `json:"summary"`
	Rationale  string             `json:"rationale"`
	MatchScore float64            `json:"match_score"`
	Breakdown  map[string]float64 `json:"breakdown"`
	Gaps       []SkillGap         `json:"gaps"`
	// Uncertainty — что в плане известно не наверняка: навык без материалов в каталоге, нет теста, мало данных.
	Uncertainty []Uncertainty    `json:"uncertainty"`
	Status      string           `json:"status"` // proposed | active | archived
	Source      string           `json:"source"` // llm | rules
	Steps       []TrajectoryStep `json:"steps"`
	Progress    float64          `json:"progress"`
	StartedAt   *time.Time       `json:"started_at,omitempty"`  // когда траекторию приняли (status=active)
	ReplacedBy  string           `json:"replaced_by,omitempty"` // новая версия после перестройки
	Pace        *Pace            `json:"pace,omitempty"`        // темп прохождения (вычисляется)
	CreatedAt   time.Time        `json:"created_at"`
	UpdatedAt   time.Time        `json:"updated_at"`
}

// Pace — насколько студент успевает по плану принятой траектории.
type Pace struct {
	Status      string `json:"status"`       // on_track | behind | ahead | finished | not_started
	CurrentWeek int    `json:"current_week"` // неделя с момента старта (с 1)
	PlannedWeek int    `json:"planned_week"` // неделя, на которой стоит первый незавершённый шаг
	WeeksBehind int    `json:"weeks_behind"` // > 0 — отставание
	Overdue     int    `json:"overdue"`      // шаги, срок которых прошёл, а они не сделаны
	WeeksLeft   int    `json:"weeks_left"`   // сколько недель плана осталось
	Hint        string `json:"hint"`
}

type StepKind string

const (
	StepCourse  StepKind = "course"
	StepEvent   StepKind = "event"
	StepVacancy StepKind = "vacancy"
	StepAction  StepKind = "action" // самостоятельное действие: пет-проект, разговор с экспертом...
	// StepTest — тест платформы: ref_id "ability:logic|numeric" (тест способностей) или "skillcheck:<навык>".
	StepTest StepKind = "test"
)

type TrajectoryStep struct {
	ID           string     `json:"id"`
	TrajectoryID string     `json:"trajectory_id"`
	Order        int        `json:"order"`
	Kind         StepKind   `json:"kind"`
	RefID        string     `json:"ref_id,omitempty"`
	Title        string     `json:"title"`
	Description  string     `json:"description"`
	Skills       []string   `json:"skills"`
	WeekFrom     int        `json:"week_from"`
	WeekTo       int        `json:"week_to"`
	Status       string     `json:"status"` // todo | in_progress | done | skipped
	CompletedAt  *time.Time `json:"completed_at,omitempty"`
	URL          string     `json:"url,omitempty"`
	StartsAt     *time.Time `json:"starts_at,omitempty"`
	// Stale — шаг устарел: past (мероприятие прошло), unavailable (курс снят), closed (вакансия закрыта).
	Stale string `json:"stale,omitempty"`
}

// Uncertainty — явная пометка неопределённости в карте траектории (не догадка, а честное «не знаем»).
type Uncertainty struct {
	Kind       string `json:"kind"`            // no_catalog_material | no_events | no_ability_test | low_profile_data | unverified_skill
	Skill      string `json:"skill,omitempty"` // навык, если пометка о нём
	Text       string `json:"text"`
	Suggestion string `json:"suggestion,omitempty"`
}

type SkillGap struct {
	Skill    string  `json:"skill"`
	Name     string  `json:"name"`
	Current  float64 `json:"current"`
	Required float64 `json:"required"`
	Weight   float64 `json:"weight"`
}

// ---------- Запись на мероприятия и уведомления ----------

type EventRegistration struct {
	ID        string    `json:"id"`
	EventID   string    `json:"event_id"`
	UserID    string    `json:"user_id"`
	Status    string    `json:"status"`             // registered | waitlisted | cancelled | attended | no_show
	Position  int       `json:"position,omitempty"` // место в листе ожидания (с 1)
	QueueNo   int64     `json:"-"`
	QueuedAt  time.Time `json:"queued_at"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// для списков
	EventTitle    string     `json:"event_title,omitempty"`
	EventStartsAt *time.Time `json:"event_starts_at,omitempty"`
	UserName      string     `json:"user_name,omitempty"`
	UserEmail     string     `json:"user_email,omitempty"`
}

// EventAvailability — свободные места и состояние записи текущего пользователя.
type EventAvailability struct {
	Event      *Event `json:"event"`
	Capacity   int    `json:"capacity"`   // 0 — без ограничений
	Registered int    `json:"registered"` // занятые места
	SeatsLeft  int    `json:"seats_left"` // -1 — без ограничений
	Waitlist   int    `json:"waitlist"`
	MyStatus   string `json:"my_status,omitempty"`
	MyPosition int    `json:"my_position,omitempty"`
}

type Notification struct {
	ID        string     `json:"id"`
	UserID    string     `json:"-"`
	Kind      string     `json:"kind"` // event_seat | event_reminder | step_overdue | weekly_digest | new_vacancy ...
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	RefKind   string     `json:"ref_kind,omitempty"`
	RefID     string     `json:"ref_id,omitempty"`
	DedupKey  string     `json:"-"`
	ReadAt    *time.Time `json:"read_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

// ---------- Портфолио ----------

type PortfolioItem struct {
	ID          string    `json:"id"`
	UserID      string    `json:"-"`
	Kind        string    `json:"kind"` // project | course | event | experience | achievement
	Title       string    `json:"title"`
	Description string    `json:"description"`
	URL         string    `json:"url,omitempty"`
	Skills      []string  `json:"skills"`
	Source      string    `json:"source"` // manual | trajectory | resume
	RefKind     string    `json:"ref_kind,omitempty"`
	RefID       string    `json:"ref_id,omitempty"`
	OccurredAt  time.Time `json:"occurred_at"`
	Hidden      bool      `json:"hidden"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ---------- Обратная связь, безопасность, учёт LLM ----------

// RatingPrefs — последние оценки студента по объектам: +1 нравится, −1 не нравится.
type RatingPrefs struct {
	Roles     map[string]int // оценка роли
	Plans     map[string]int // оценка траектории — по id её роли
	Courses   map[string]int
	Events    map[string]int
	Vacancies map[string]int
}

type Feedback struct {
	ID         string `json:"id"`
	UserID     string `json:"user_id"`
	TargetType string `json:"target_type"` // message | trajectory | step | role | course | event | vacancy
	TargetID   string `json:"target_id"`
	// Оценка задаётся одним из способов: Vote ("like" | "dislike") или Stars (1..5).
	// Rating — прежнее поле: -1 / 1 — голос, 2..5 — звёзды; в ответе — сохранённое значение шкалы.
	Vote      string    `json:"vote,omitempty"`
	Stars     int       `json:"stars,omitempty"`
	Rating    int       `json:"rating"`
	Scale     string    `json:"scale"` // vote | stars
	Sign      int       `json:"sign"`  // -1 не нравится, 0 нейтрально, 1 нравится
	Comment   string    `json:"comment"`
	CreatedAt time.Time `json:"created_at"`
}

type SafetyFlag struct {
	ID        string    `json:"id"`
	UserID    string    `json:"user_id"`
	SessionID string    `json:"session_id"`
	Category  string    `json:"category"` // distress | self_harm | abuse
	Excerpt   string    `json:"excerpt"`
	Resolved  bool      `json:"resolved"`
	CreatedAt time.Time `json:"created_at"`
}

type LLMUsage struct {
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	Purpose      string `json:"purpose"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	LatencyMS    int64  `json:"latency_ms"`
	UserID       string `json:"user_id"`
	OK           bool   `json:"ok"`
}

// ---------- Подтверждение навыков ----------

// SkillCheckAttempt — попытка подтвердить навык мини-задачами.
type SkillCheckAttempt struct {
	ID         string          `json:"id"`
	UserID     string          `json:"-"`
	Skill      string          `json:"skill"`
	Items      json.RawMessage `json:"-"`
	Answers    json.RawMessage `json:"-"`
	Correct    int             `json:"correct"`
	Total      int             `json:"total"`
	Level      *float64        `json:"level,omitempty"`
	Status     string          `json:"status"` // started | finished
	StartedAt  time.Time       `json:"started_at"`
	ExpiresAt  time.Time       `json:"expires_at"`
	FinishedAt *time.Time      `json:"finished_at,omitempty"`
}
