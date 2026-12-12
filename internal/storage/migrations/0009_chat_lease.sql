-- Аренда беседы: пока один экземпляр сервиса отвечает на сообщение, другой ждёт.
-- Аренда с ограниченным сроком, поэтому упавший экземпляр не блокирует беседу навсегда.
ALTER TABLE chat_sessions ADD COLUMN IF NOT EXISTS lease_owner TEXT;
ALTER TABLE chat_sessions ADD COLUMN IF NOT EXISTS lease_until TIMESTAMPTZ;
