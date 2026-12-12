-- Раздельные шкалы оценок: голос «нравится / не нравится» и звёзды 1..5.
-- sign — итоговый знак для подбора: -1 дизлайк, 0 нейтрально, 1 лайк.
ALTER TABLE feedback ADD COLUMN IF NOT EXISTS scale TEXT NOT NULL DEFAULT 'vote';
ALTER TABLE feedback ADD COLUMN IF NOT EXISTS sign SMALLINT NOT NULL DEFAULT 0;

-- Старые записи: -1/1 — голос, 2..5 — звёзды (как их понимал сервис до разделения).
UPDATE feedback SET scale = CASE WHEN rating IN (-1, 1) THEN 'vote' ELSE 'stars' END,
                    sign  = CASE WHEN rating IN (-1, 2) THEN -1 WHEN rating IN (1, 4, 5) THEN 1 ELSE 0 END;

ALTER TABLE feedback ADD CONSTRAINT feedback_scale_chk CHECK (
    (scale = 'vote' AND rating IN (-1, 1)) OR (scale = 'stars' AND rating BETWEEN 1 AND 5));
