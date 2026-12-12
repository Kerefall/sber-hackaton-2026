-- Задачи для подтверждения навыков, которые пишут методисты (вручную или черновиком от LLM).
-- В банк попадают только одобренные: draft → approved | rejected; одобренную можно снять (retired).
CREATE TABLE skill_questions (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    skill       TEXT NOT NULL,
    tier        INT  NOT NULL CHECK (tier BETWEEN 2 AND 4),
    topic       TEXT NOT NULL DEFAULT '',
    text        TEXT NOT NULL,
    options     JSONB NOT NULL DEFAULT '[]',
    answer      INT  NOT NULL DEFAULT 0,
    explain     TEXT NOT NULL DEFAULT '',
    status      TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'approved', 'rejected', 'retired')),
    source      TEXT NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'llm')),
    author_id   UUID REFERENCES users(id) ON DELETE SET NULL,
    reviewer_id UUID REFERENCES users(id) ON DELETE SET NULL,
    review_note TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    reviewed_at TIMESTAMPTZ
);
CREATE INDEX skill_questions_status_idx ON skill_questions(status, skill);
