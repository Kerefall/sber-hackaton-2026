-- Доставка уведомлений в Telegram.
CREATE TABLE IF NOT EXISTS telegram_links (
    user_id   UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    chat_id   BIGINT NOT NULL UNIQUE,
    username  TEXT NOT NULL DEFAULT '',
    kinds     TEXT[] NOT NULL DEFAULT '{}', -- какие уведомления присылать; пусто — все
    linked_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Одноразовые коды привязки (в базе — только хеш кода).
CREATE TABLE IF NOT EXISTS telegram_link_codes (
    code_hash  TEXT PRIMARY KEY,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS telegram_link_codes_user_idx ON telegram_link_codes (user_id);

-- Очередь отправки: уведомление остаётся в приложении, здесь — только статус доставки в Telegram.
ALTER TABLE notifications ADD COLUMN IF NOT EXISTS tg_sent_at  TIMESTAMPTZ;
ALTER TABLE notifications ADD COLUMN IF NOT EXISTS tg_attempts INT NOT NULL DEFAULT 0;
ALTER TABLE notifications ADD COLUMN IF NOT EXISTS tg_next_at  TIMESTAMPTZ;
ALTER TABLE notifications ADD COLUMN IF NOT EXISTS tg_error    TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS notifications_tg_pending_idx ON notifications (created_at) WHERE tg_sent_at IS NULL;
