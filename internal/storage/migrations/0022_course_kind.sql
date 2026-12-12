-- Тип обучающего материала: курс партнёра или статья / видео / аудио раздела «Развитие».
ALTER TABLE courses ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'course';
