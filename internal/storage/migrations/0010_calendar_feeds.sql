-- Ссылка-подписка на календарь: приложения календаря не умеют передавать токен входа,
-- поэтому у студента своя секретная ссылка. Хранится только хеш.
CREATE TABLE IF NOT EXISTS calendar_feeds (
    user_id    UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
