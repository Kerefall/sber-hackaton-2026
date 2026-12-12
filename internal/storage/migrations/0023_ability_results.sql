-- Результаты тестов способностей платформы (логическая и числовая секции).
-- Партнёр выгружает их по обезличенному PersonId; студент связывается с PersonId через профиль.
ALTER TABLE student_profiles ADD COLUMN IF NOT EXISTS person_id TEXT;
CREATE UNIQUE INDEX IF NOT EXISTS student_profiles_person_idx ON student_profiles(person_id) WHERE person_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS ability_results (
    person_id    TEXT NOT NULL,
    test         TEXT NOT NULL CHECK (test IN ('logic', 'numeric')),
    attempt      INT  NOT NULL DEFAULT 1,
    score        DOUBLE PRECISION NOT NULL,
    max_score    DOUBLE PRECISION NOT NULL,
    percent      DOUBLE PRECISION NOT NULL,
    completed_at DATE,
    source       TEXT NOT NULL DEFAULT 'xlsx',
    imported_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (person_id, test, attempt)
);
