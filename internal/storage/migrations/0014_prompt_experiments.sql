-- A/B-проверка промптов: варианты добавляют инструкции к системному промпту одной задачи (purpose).
CREATE TABLE IF NOT EXISTS prompt_experiments (
    id          TEXT PRIMARY KEY,
    purpose     TEXT NOT NULL,                    -- chat | roleplay | plan
    description TEXT NOT NULL DEFAULT '',
    variants    JSONB NOT NULL,                   -- [{key, weight, instructions}], первый — контрольный
    status      TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'running', 'stopped')),
    winner      TEXT NOT NULL DEFAULT '',
    created_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at  TIMESTAMPTZ,
    stopped_at  TIMESTAMPTZ
);
-- в каждый момент для задачи идёт не больше одного эксперимента, иначе их влияние не разделить
CREATE UNIQUE INDEX IF NOT EXISTS prompt_experiments_running_idx ON prompt_experiments(purpose) WHERE status = 'running';

-- Показ варианта: какой ответ (сообщение) или траектория получены с ним.
CREATE TABLE IF NOT EXISTS experiment_exposures (
    id            BIGSERIAL PRIMARY KEY,
    experiment_id TEXT NOT NULL REFERENCES prompt_experiments(id) ON DELETE CASCADE,
    variant       TEXT NOT NULL,
    user_id       UUID REFERENCES users(id) ON DELETE SET NULL,
    ref_kind      TEXT NOT NULL,                  -- message | trajectory
    ref_id        UUID NOT NULL,
    by_llm        BOOLEAN NOT NULL DEFAULT true,  -- false — модель не ответила, ответ собран правилами
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS experiment_exposures_exp_idx ON experiment_exposures(experiment_id, variant);
