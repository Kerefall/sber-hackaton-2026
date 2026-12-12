-- Курсы, за которые студенту уже начислен прирост навыков.
-- Повторная отметка «пройдено» (в том числе в другой траектории) навыки больше не повышает.
CREATE TABLE IF NOT EXISTS course_credits (
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    course_id  TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, course_id)
);
