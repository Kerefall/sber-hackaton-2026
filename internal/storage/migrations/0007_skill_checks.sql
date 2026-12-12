-- Попытки подтверждения навыков мини-задачами.
CREATE TABLE IF NOT EXISTS skill_check_attempts (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    skill       TEXT NOT NULL,
    items       JSONB NOT NULL,              -- задачи и порядок вариантов
    answers     JSONB NOT NULL DEFAULT '{}', -- ответы студента
    correct     INT NOT NULL DEFAULT 0,
    total       INT NOT NULL DEFAULT 0,
    level       REAL,                        -- подтверждённый уровень
    status      TEXT NOT NULL DEFAULT 'started' CHECK (status IN ('started', 'finished')),
    started_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at  TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS skill_check_user_idx ON skill_check_attempts (user_id, skill, started_at DESC);
