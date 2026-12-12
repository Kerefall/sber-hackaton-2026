CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE users (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email         TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    full_name     TEXT NOT NULL DEFAULT '',
    role          TEXT NOT NULL DEFAULT 'student',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE student_profiles (
    user_id        UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    university     TEXT NOT NULL DEFAULT '',
    faculty        TEXT NOT NULL DEFAULT '',
    specialty      TEXT NOT NULL DEFAULT '',
    course_year    INT  NOT NULL DEFAULT 0,
    city           TEXT NOT NULL DEFAULT '',
    about          TEXT NOT NULL DEFAULT '',
    goals          TEXT NOT NULL DEFAULT '',
    skills         JSONB NOT NULL DEFAULT '[]',
    interests      JSONB NOT NULL DEFAULT '[]',
    "values"       JSONB NOT NULL DEFAULT '[]',
    constraints    JSONB NOT NULL DEFAULT '[]',
    experience     JSONB NOT NULL DEFAULT '[]',
    liked_roles    JSONB NOT NULL DEFAULT '[]',
    disliked_roles JSONB NOT NULL DEFAULT '[]',
    prefer_format  TEXT NOT NULL DEFAULT 'any',
    weekly_hours   INT  NOT NULL DEFAULT 0,
    completeness   DOUBLE PRECISION NOT NULL DEFAULT 0,
    missing        JSONB NOT NULL DEFAULT '[]',
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE skills (
    id       TEXT PRIMARY KEY,
    name     TEXT NOT NULL,
    category TEXT NOT NULL DEFAULT 'hard',
    aliases  JSONB NOT NULL DEFAULT '[]'
);

CREATE TABLE assessments (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source      TEXT NOT NULL,
    kind        TEXT NOT NULL,
    scores      JSONB NOT NULL DEFAULT '{}',
    summary     TEXT NOT NULL DEFAULT '',
    external_id TEXT,
    taken_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (source, external_id)
);
CREATE INDEX assessments_user_idx ON assessments(user_id, taken_at DESC);

CREATE TABLE job_roles (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    external_id TEXT UNIQUE,
    title       TEXT NOT NULL,
    area        TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    day_in_life TEXT NOT NULL DEFAULT '',
    skills      JSONB NOT NULL DEFAULT '[]',
    tags        JSONB NOT NULL DEFAULT '[]',
    "values"    JSONB NOT NULL DEFAULT '[]',
    salary_from INT NOT NULL DEFAULT 0,
    salary_to   INT NOT NULL DEFAULT 0,
    outlook     TEXT NOT NULL DEFAULT '',
    entry_level TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE courses (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    external_id    TEXT UNIQUE,
    title          TEXT NOT NULL,
    description    TEXT NOT NULL DEFAULT '',
    provider       TEXT NOT NULL DEFAULT '',
    format         TEXT NOT NULL DEFAULT 'online',
    level          TEXT NOT NULL DEFAULT 'beginner',
    duration_hours INT  NOT NULL DEFAULT 0,
    skills         JSONB NOT NULL DEFAULT '[]',
    url            TEXT NOT NULL DEFAULT '',
    price          INT  NOT NULL DEFAULT 0,
    starts_at      TIMESTAMPTZ,
    is_active      BOOLEAN NOT NULL DEFAULT TRUE
);

CREATE TABLE events (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    external_id     TEXT UNIQUE,
    title           TEXT NOT NULL,
    kind            TEXT NOT NULL DEFAULT 'meetup',
    description     TEXT NOT NULL DEFAULT '',
    expert_name     TEXT NOT NULL DEFAULT '',
    expert_position TEXT NOT NULL DEFAULT '',
    starts_at       TIMESTAMPTZ NOT NULL,
    duration_min    INT NOT NULL DEFAULT 60,
    format          TEXT NOT NULL DEFAULT 'online',
    location        TEXT NOT NULL DEFAULT '',
    skills          JSONB NOT NULL DEFAULT '[]',
    role_ids        JSONB NOT NULL DEFAULT '[]',
    url             TEXT NOT NULL DEFAULT '',
    capacity        INT NOT NULL DEFAULT 0
);
CREATE INDEX events_starts_idx ON events(starts_at);

CREATE TABLE vacancies (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    external_id  TEXT UNIQUE,
    title        TEXT NOT NULL,
    company      TEXT NOT NULL DEFAULT '',
    role_id      UUID REFERENCES job_roles(id) ON DELETE SET NULL,
    level        TEXT NOT NULL DEFAULT 'internship',
    description  TEXT NOT NULL DEFAULT '',
    skills       JSONB NOT NULL DEFAULT '[]',
    city         TEXT NOT NULL DEFAULT '',
    format       TEXT NOT NULL DEFAULT 'offline',
    salary_from  INT NOT NULL DEFAULT 0,
    salary_to    INT NOT NULL DEFAULT 0,
    url          TEXT NOT NULL DEFAULT '',
    is_active    BOOLEAN NOT NULL DEFAULT TRUE,
    published_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX vacancies_role_idx ON vacancies(role_id) WHERE is_active;

CREATE TABLE chat_sessions (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    mode       TEXT NOT NULL DEFAULT 'explore',
    role_id    UUID REFERENCES job_roles(id) ON DELETE SET NULL,
    title      TEXT NOT NULL DEFAULT '',
    state      JSONB NOT NULL DEFAULT '{}',
    status     TEXT NOT NULL DEFAULT 'active',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX chat_sessions_user_idx ON chat_sessions(user_id, updated_at DESC);

CREATE TABLE chat_messages (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    session_id UUID NOT NULL REFERENCES chat_sessions(id) ON DELETE CASCADE,
    role       TEXT NOT NULL,
    content    TEXT NOT NULL,
    meta       JSONB NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX chat_messages_session_idx ON chat_messages(session_id, created_at);

CREATE TABLE trajectories (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    session_id  UUID REFERENCES chat_sessions(id) ON DELETE SET NULL,
    role_id     UUID REFERENCES job_roles(id) ON DELETE SET NULL,
    kind        TEXT NOT NULL,
    title       TEXT NOT NULL,
    summary     TEXT NOT NULL DEFAULT '',
    rationale   TEXT NOT NULL DEFAULT '',
    match_score DOUBLE PRECISION NOT NULL DEFAULT 0,
    breakdown   JSONB NOT NULL DEFAULT '{}',
    gaps        JSONB NOT NULL DEFAULT '[]',
    status      TEXT NOT NULL DEFAULT 'proposed',
    source      TEXT NOT NULL DEFAULT 'rules',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX trajectories_user_idx ON trajectories(user_id, created_at DESC);

CREATE TABLE trajectory_steps (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    trajectory_id UUID NOT NULL REFERENCES trajectories(id) ON DELETE CASCADE,
    ord           INT  NOT NULL,
    kind          TEXT NOT NULL,
    ref_id        UUID,
    title         TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    skills        JSONB NOT NULL DEFAULT '[]',
    week_from     INT NOT NULL DEFAULT 0,
    week_to       INT NOT NULL DEFAULT 0,
    status        TEXT NOT NULL DEFAULT 'todo',
    completed_at  TIMESTAMPTZ
);
CREATE INDEX trajectory_steps_traj_idx ON trajectory_steps(trajectory_id, ord);

CREATE TABLE feedback (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    target_type TEXT NOT NULL,
    target_id   TEXT NOT NULL,
    rating      INT  NOT NULL,
    comment     TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE safety_flags (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    session_id UUID REFERENCES chat_sessions(id) ON DELETE SET NULL,
    category   TEXT NOT NULL,
    excerpt    TEXT NOT NULL DEFAULT '',
    resolved   BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE llm_usage (
    id            BIGSERIAL PRIMARY KEY,
    user_id       UUID,
    provider      TEXT NOT NULL,
    model         TEXT NOT NULL,
    purpose       TEXT NOT NULL,
    input_tokens  BIGINT NOT NULL DEFAULT 0,
    output_tokens BIGINT NOT NULL DEFAULT 0,
    latency_ms    BIGINT NOT NULL DEFAULT 0,
    ok            BOOLEAN NOT NULL DEFAULT TRUE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
