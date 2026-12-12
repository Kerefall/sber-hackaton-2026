-- Куратор отмечает, что связался со студентом: сигнал риска скрывается на две недели,
-- если за это время не появилось новых причин.
CREATE TABLE IF NOT EXISTS risk_acks (
    user_id   UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    acked_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    note      TEXT NOT NULL DEFAULT '',
    signals   TEXT[] NOT NULL DEFAULT '{}', -- какие сигналы были на момент отметки
    acked_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
