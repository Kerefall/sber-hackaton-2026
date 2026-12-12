-- Тренажёр собеседования: вопросы под роль, ответы студента и их разбор.
CREATE TABLE IF NOT EXISTS interviews (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role_id     UUID,
    role_title  TEXT NOT NULL DEFAULT '',
    questions   JSONB NOT NULL,
    answers     JSONB NOT NULL DEFAULT '{}'::jsonb,  -- номер вопроса → {text, feedback}
    status      TEXT NOT NULL DEFAULT 'started' CHECK (status IN ('started', 'finished')),
    summary     JSONB,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS interviews_user_idx ON interviews(user_id, created_at DESC);
