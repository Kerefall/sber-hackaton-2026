-- Индексы для аналитики когорт и удержания (нагрузочный тест: без них запрос когорт читал
-- все сообщения и шаги целиком) и для поиска устаревших шагов в планах.
CREATE INDEX IF NOT EXISTS chat_messages_user_created_idx ON chat_messages(created_at) WHERE role = 'user';
CREATE INDEX IF NOT EXISTS trajectory_steps_completed_idx ON trajectory_steps(completed_at) WHERE completed_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS users_role_created_idx ON users(role, created_at);
