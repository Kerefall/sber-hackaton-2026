-- Итоги студентов: приглашение на собеседование, стажировка, оффер, работа.
-- Связаны с траекторией, по которой студент шёл, — так видно, какие планы реально работают.
CREATE TABLE IF NOT EXISTS outcomes (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind          TEXT NOT NULL CHECK (kind IN ('interview', 'internship', 'offer', 'job')),
    company       TEXT NOT NULL DEFAULT '',
    title         TEXT NOT NULL DEFAULT '',
    role_id       UUID REFERENCES job_roles(id) ON DELETE SET NULL,
    vacancy_id    UUID REFERENCES vacancies(id) ON DELETE SET NULL,
    trajectory_id UUID REFERENCES trajectories(id) ON DELETE SET NULL,
    via_platform  BOOLEAN NOT NULL DEFAULT false, -- нашёл через вакансию платформы
    happened_on   DATE NOT NULL,
    note          TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS outcomes_user_idx ON outcomes(user_id, happened_on DESC);
CREATE INDEX IF NOT EXISTS outcomes_trajectory_idx ON outcomes(trajectory_id) WHERE trajectory_id IS NOT NULL;
