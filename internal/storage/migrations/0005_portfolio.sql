-- Портфолио студента: пройденные курсы, посещённые мероприятия и проекты (автоматически из траектории)
-- плюс собственные записи. Из него собирается резюме.
CREATE TABLE portfolio_items (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind        TEXT NOT NULL CHECK (kind IN ('project', 'course', 'event', 'experience', 'achievement')),
    title       TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    url         TEXT NOT NULL DEFAULT '',
    skills      JSONB NOT NULL DEFAULT '[]',
    source      TEXT NOT NULL DEFAULT 'manual', -- manual | trajectory | resume
    ref_kind    TEXT NOT NULL DEFAULT '',
    ref_id      TEXT NOT NULL DEFAULT '',
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    hidden      BOOLEAN NOT NULL DEFAULT FALSE, -- скрыть из резюме, не удаляя
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX portfolio_user_idx ON portfolio_items(user_id, occurred_at DESC);
-- автоматическая запись создаётся один раз на курс / мероприятие / шаг
CREATE UNIQUE INDEX portfolio_auto_uniq ON portfolio_items(user_id, ref_kind, ref_id) WHERE ref_id <> '';
