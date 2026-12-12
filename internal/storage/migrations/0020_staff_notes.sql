-- Заметки и задачи кураторов по студенту. Студент их не видит; удаляются вместе с его учётной записью.
CREATE TABLE IF NOT EXISTS staff_notes (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    student_id  UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    author_id   UUID REFERENCES users(id) ON DELETE SET NULL,
    kind        TEXT NOT NULL CHECK (kind IN ('note', 'task')),
    body        TEXT NOT NULL CHECK (length(body) BETWEEN 1 AND 4000),
    pinned      BOOLEAN NOT NULL DEFAULT false,
    assignee_id UUID REFERENCES users(id) ON DELETE SET NULL, -- для задач: кто делает
    due_on      DATE,
    done_at     TIMESTAMPTZ,
    done_by     UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (kind = 'task' OR (assignee_id IS NULL AND due_on IS NULL AND done_at IS NULL))
);
CREATE INDEX IF NOT EXISTS staff_notes_student_idx ON staff_notes(student_id, created_at DESC);
CREATE INDEX IF NOT EXISTS staff_tasks_open_idx ON staff_notes(assignee_id, due_on) WHERE kind = 'task' AND done_at IS NULL;
