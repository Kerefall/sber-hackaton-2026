-- Оценки участвуют в подборе: по каждому объекту нужна последняя оценка студента.
CREATE INDEX IF NOT EXISTS feedback_user_target_idx ON feedback(user_id, target_type, target_id, created_at DESC);
