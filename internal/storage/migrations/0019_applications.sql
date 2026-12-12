-- Трекер откликов: куда студент откликнулся и что дальше. Переход в «собеседование», «оффер»
-- или «принят» сам записывает итог (outcomes) — так аналитика итогов не зависит от памяти студента.
CREATE TABLE IF NOT EXISTS applications (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id           UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    vacancy_id        UUID REFERENCES vacancies(id) ON DELETE SET NULL,
    role_id           UUID REFERENCES job_roles(id) ON DELETE SET NULL,
    company           TEXT NOT NULL DEFAULT '',
    title             TEXT NOT NULL DEFAULT '',
    url               TEXT NOT NULL DEFAULT '',
    kind              TEXT NOT NULL DEFAULT 'job' CHECK (kind IN ('internship', 'job')),
    status            TEXT NOT NULL CHECK (status IN ('saved', 'applied', 'interview', 'offer', 'accepted', 'rejected', 'withdrawn')),
    history           JSONB NOT NULL DEFAULT '[]', -- [{status, at}]
    status_changed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    applied_on        DATE,
    next_step         TEXT NOT NULL DEFAULT '',
    next_step_at      TIMESTAMPTZ,
    note              TEXT NOT NULL DEFAULT '',
    outcome_kinds     TEXT[] NOT NULL DEFAULT '{}', -- какие итоги уже записаны из этого отклика
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS applications_user_idx ON applications(user_id, updated_at DESC);
-- на одну вакансию платформы — один отклик студента
CREATE UNIQUE INDEX IF NOT EXISTS applications_user_vacancy_uq ON applications(user_id, vacancy_id) WHERE vacancy_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS applications_next_step_idx ON applications(next_step_at) WHERE next_step_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS applications_applied_idx ON applications(status_changed_at) WHERE status = 'applied';
