-- Общие для всех экземпляров сервиса лимиты запросов: скользящее окно по отметкам времени.
-- Ключ хранится в виде хеша (для входа это email — сам адрес в таблицу не попадает).
CREATE TABLE IF NOT EXISTS rate_limits (
    bucket     TEXT NOT NULL,
    key_hash   TEXT NOT NULL,
    hits       TIMESTAMPTZ[] NOT NULL DEFAULT '{}',
    allowed    BOOLEAN NOT NULL DEFAULT true,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (bucket, key_hash)
);
CREATE INDEX IF NOT EXISTS rate_limits_updated_idx ON rate_limits (updated_at);
