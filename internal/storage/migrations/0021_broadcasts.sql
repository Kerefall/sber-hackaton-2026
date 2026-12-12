-- Рассылки кураторов по сегменту студентов. Каждому получателю создаётся уведомление kind='broadcast'
-- (ref_kind='broadcast', ref_id = id рассылки); прочтения считаются по notifications.read_at.
CREATE TABLE IF NOT EXISTS broadcasts (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    author_id   UUID REFERENCES users(id) ON DELETE SET NULL,
    title       TEXT NOT NULL,
    body        TEXT NOT NULL,
    segment     JSONB NOT NULL,
    recipients  INT NOT NULL DEFAULT 0,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS broadcasts_created_idx ON broadcasts(created_at DESC);
CREATE INDEX IF NOT EXISTS notifications_ref_idx ON notifications(ref_kind, ref_id) WHERE ref_kind = 'broadcast';
