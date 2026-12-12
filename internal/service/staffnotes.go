package service

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/storage"
)

// Заметки и задачи кураторов по студенту. Студент их не видит. Править текст и удалять может автор
// или администратор; отметить задачу выполненной — ещё и исполнитель.

const maxStaffNotesPerStudent = 500

// Actor — кто действует в кабинете сотрудника.
type Actor struct {
	ID   string
	Role domain.UserRole
}

func (a Actor) isAdmin() bool { return a.Role == domain.RoleAdmin }

type StaffNoteInput struct {
	Kind       string `json:"kind"` // note | task, по умолчанию note
	Body       string `json:"body"`
	Pinned     bool   `json:"pinned"`
	AssigneeID string `json:"assignee_id"` // для задачи; по умолчанию — автор
	DueOn      string `json:"due_on"`      // ГГГГ-ММ-ДД
}

type StaffNotePatch struct {
	Body       *string `json:"body"`
	Pinned     *bool   `json:"pinned"`
	AssigneeID *string `json:"assignee_id"`
	DueOn      *string `json:"due_on"` // пустая строка снимает срок
	Done       *bool   `json:"done"`
}

// StaffNoteView — запись с признаками срока для задач.
type StaffNoteView struct {
	storage.StaffNote
	Overdue  bool `json:"overdue,omitempty"`
	DueToday bool `json:"due_today,omitempty"`
	CanEdit  bool `json:"can_edit"`
}

type StaffNotesResult struct {
	Notes     []StaffNoteView `json:"notes"`
	OpenTasks int             `json:"open_tasks"`
	Overdue   int             `json:"overdue"`
}

func noteView(n storage.StaffNote, a Actor, today time.Time) StaffNoteView {
	v := StaffNoteView{StaffNote: n, CanEdit: a.isAdmin() || n.AuthorID == a.ID}
	if n.Kind == "task" && n.DoneAt == nil && n.DueOn != nil {
		due := time.Date(n.DueOn.Year(), n.DueOn.Month(), n.DueOn.Day(), 0, 0, 0, 0, time.UTC)
		v.Overdue = due.Before(today)
		v.DueToday = due.Equal(today)
	}
	return v
}

func (s *Service) requireStudent(ctx context.Context, id string) (*domain.User, error) {
	if !isUUID(id) {
		return nil, domain.ErrNotFound
	}
	u, err := s.store.UserByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if u.Role != domain.RoleStudent {
		return nil, fmt.Errorf("%w: заметки ведутся только по студентам", domain.ErrValidation)
	}
	return u, nil
}

// requireStaffUser — исполнитель задачи должен быть куратором или администратором.
func (s *Service) requireStaffUser(ctx context.Context, id string) error {
	if !isUUID(id) {
		return fmt.Errorf("%w: исполнитель не найден", domain.ErrValidation)
	}
	u, err := s.store.UserByID(ctx, id)
	if err != nil || (u.Role != domain.RoleCurator && u.Role != domain.RoleAdmin) {
		return fmt.Errorf("%w: исполнителем может быть только куратор или администратор", domain.ErrValidation)
	}
	return nil
}

func parseDueOn(raw string) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	t, err := time.Parse("2006-01-02", raw)
	today := mskToday(time.Now())
	if err != nil || t.Before(today.AddDate(-1, 0, 0)) || t.After(today.AddDate(2, 0, 0)) {
		return nil, fmt.Errorf("%w: due_on — дата ГГГГ-ММ-ДД в пределах двух лет", domain.ErrValidation)
	}
	return &t, nil
}

func checkNoteBody(body string) error {
	n := utf8.RuneCountInString(body)
	if n == 0 {
		return fmt.Errorf("%w: текст заметки пуст", domain.ErrValidation)
	}
	if n > 4000 {
		return fmt.Errorf("%w: заметка — до 4000 символов", domain.ErrValidation)
	}
	return nil
}

func (s *Service) StaffNotes(ctx context.Context, a Actor, studentID string) (*StaffNotesResult, error) {
	if _, err := s.requireStudent(ctx, studentID); err != nil {
		return nil, err
	}
	notes, err := s.store.StaffNotes(ctx, studentID)
	if err != nil {
		return nil, err
	}
	return notesResult(notes, a), nil
}

func notesResult(notes []storage.StaffNote, a Actor) *StaffNotesResult {
	today := mskToday(time.Now())
	res := &StaffNotesResult{Notes: make([]StaffNoteView, 0, len(notes))}
	for _, n := range notes {
		v := noteView(n, a, today)
		if n.Kind == "task" && n.DoneAt == nil {
			res.OpenTasks++
		}
		if v.Overdue {
			res.Overdue++
		}
		res.Notes = append(res.Notes, v)
	}
	return res
}

func (s *Service) AddStaffNote(ctx context.Context, a Actor, studentID string, in StaffNoteInput) (*StaffNoteView, error) {
	if _, err := s.requireStudent(ctx, studentID); err != nil {
		return nil, err
	}
	if !s.allowWrite(ctx, a.ID) {
		return nil, domain.ErrRateLimited
	}
	n := &storage.StaffNote{StudentID: studentID, AuthorID: a.ID, Kind: strings.TrimSpace(in.Kind),
		Body: strings.TrimSpace(in.Body), Pinned: in.Pinned}
	if n.Kind == "" {
		n.Kind = "note"
	}
	if n.Kind != "note" && n.Kind != "task" {
		return nil, fmt.Errorf("%w: kind — note или task", domain.ErrValidation)
	}
	if err := checkNoteBody(n.Body); err != nil {
		return nil, err
	}
	if n.Kind == "note" && (in.AssigneeID != "" || in.DueOn != "") {
		return nil, fmt.Errorf("%w: исполнитель и срок бывают только у задачи (kind=task)", domain.ErrValidation)
	}
	if n.Kind == "task" {
		n.AssigneeID = strings.TrimSpace(in.AssigneeID)
		if n.AssigneeID == "" {
			n.AssigneeID = a.ID
		} else if err := s.requireStaffUser(ctx, n.AssigneeID); err != nil {
			return nil, err
		}
		var err error
		if n.DueOn, err = parseDueOn(in.DueOn); err != nil {
			return nil, err
		}
	}
	if cnt, err := s.store.CountStaffNotes(ctx, studentID); err != nil {
		return nil, err
	} else if cnt >= maxStaffNotesPerStudent {
		return nil, fmt.Errorf("%w: по студенту уже %d записей — удалите устаревшие", domain.ErrConflict, maxStaffNotesPerStudent)
	}
	if err := s.store.AddStaffNote(ctx, n); err != nil {
		return nil, err
	}
	v := noteView(*n, a, mskToday(time.Now()))
	return &v, nil
}

func (s *Service) UpdateStaffNote(ctx context.Context, a Actor, id string, p StaffNotePatch) (*StaffNoteView, error) {
	if !isUUID(id) {
		return nil, domain.ErrNotFound
	}
	if !s.allowWrite(ctx, a.ID) {
		return nil, domain.ErrRateLimited
	}
	if p.AssigneeID != nil && strings.TrimSpace(*p.AssigneeID) != "" {
		if err := s.requireStaffUser(ctx, strings.TrimSpace(*p.AssigneeID)); err != nil {
			return nil, err
		}
	}
	n, err := s.store.UpdateStaffNote(ctx, id, func(n *storage.StaffNote) error {
		owner := a.isAdmin() || n.AuthorID == a.ID
		editsContent := p.Body != nil || p.Pinned != nil || p.AssigneeID != nil || p.DueOn != nil
		if editsContent && !owner {
			return fmt.Errorf("%w: менять заметку может её автор или администратор", domain.ErrForbidden)
		}
		if p.Done != nil && !owner && n.AssigneeID != a.ID {
			return fmt.Errorf("%w: закрыть задачу может автор, исполнитель или администратор", domain.ErrForbidden)
		}
		if p.Body != nil {
			n.Body = strings.TrimSpace(*p.Body)
			if err := checkNoteBody(n.Body); err != nil {
				return err
			}
		}
		if p.Pinned != nil {
			n.Pinned = *p.Pinned
		}
		if n.Kind != "task" && (p.AssigneeID != nil || p.DueOn != nil || p.Done != nil) {
			return fmt.Errorf("%w: исполнитель, срок и выполнение бывают только у задачи", domain.ErrValidation)
		}
		if p.AssigneeID != nil {
			n.AssigneeID = strings.TrimSpace(*p.AssigneeID)
			if n.AssigneeID == "" {
				n.AssigneeID = a.ID
			}
		}
		if p.DueOn != nil {
			d, err := parseDueOn(*p.DueOn)
			if err != nil {
				return err
			}
			n.DueOn = d
		}
		if p.Done != nil {
			switch {
			case *p.Done && n.DoneAt == nil:
				now := time.Now()
				n.DoneAt, n.DoneBy = &now, a.ID
			case !*p.Done:
				n.DoneAt, n.DoneBy = nil, ""
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	v := noteView(*n, a, mskToday(time.Now()))
	return &v, nil
}

func (s *Service) DeleteStaffNote(ctx context.Context, a Actor, id string) error {
	if !isUUID(id) {
		return domain.ErrNotFound
	}
	n, err := s.store.GetStaffNote(ctx, id)
	if err != nil {
		return err
	}
	if !a.isAdmin() && n.AuthorID != a.ID {
		return fmt.Errorf("%w: удалить заметку может её автор или администратор", domain.ErrForbidden)
	}
	return s.store.DeleteStaffNote(ctx, id)
}

// StaffTasks — задачи: scope mine (мои, по умолчанию) или all; status open (по умолчанию), done, all.
func (s *Service) StaffTasks(ctx context.Context, a Actor, scope, status string) (*StaffNotesResult, error) {
	if status == "" {
		status = "open"
	}
	if status != "open" && status != "done" && status != "all" {
		return nil, fmt.Errorf("%w: status — open, done или all", domain.ErrValidation)
	}
	assignee := a.ID
	switch scope {
	case "", "mine":
	case "all":
		assignee = ""
	default:
		return nil, fmt.Errorf("%w: scope — mine или all", domain.ErrValidation)
	}
	tasks, err := s.store.StaffTasks(ctx, assignee, status, 500)
	if err != nil {
		return nil, err
	}
	return notesResult(tasks, a), nil
}
