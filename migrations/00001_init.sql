-- +goose Up
-- id is the GitHub numeric user ID, which survives login renames.
CREATE TABLE users (
    id         BIGINT PRIMARY KEY,
    login      TEXT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Projects group the decisions, specs and epics. Every user reads every
-- project; user_id records who created one. A deleted project is only marked
-- inactive, so its rows stay, and its name can be reused by a new project.
-- description, repo_url and website are optional free text ('' when unset).
CREATE TABLE projects (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id     BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    repo_url    TEXT NOT NULL DEFAULT '',
    website     TEXT NOT NULL DEFAULT '',
    active      BOOLEAN NOT NULL DEFAULT true,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX projects_active_name ON projects (name) WHERE active;

-- Only a SHA-256 hash of each token is stored; prefix is its first characters,
-- shown so the owner can tell keys apart. Names are unique per user.
CREATE TABLE api_keys (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    token_hash BYTEA NOT NULL UNIQUE,
    prefix     TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, name)
);

-- Decisions are readable by every user; user_id records who created one.
-- content is markdown, and TEXT has no length limit in Postgres.
CREATE TABLE decisions (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    project_id BIGINT NOT NULL REFERENCES projects (id),
    title      TEXT NOT NULL,
    content    TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX decisions_project_id ON decisions (project_id);

-- Specs and epics, like decisions, are markdown documents readable by every
-- user; user_id records who created one. They get their own tables because
-- each will gain its own fields and links.
CREATE TABLE specs (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    project_id BIGINT NOT NULL REFERENCES projects (id),
    title      TEXT NOT NULL,
    content    TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX specs_project_id ON specs (project_id);

CREATE TABLE epics (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    project_id BIGINT NOT NULL REFERENCES projects (id),
    title      TEXT NOT NULL,
    content    TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX epics_project_id ON epics (project_id);

-- +goose Down
DROP TABLE epics;
DROP TABLE specs;
DROP TABLE decisions;
DROP TABLE api_keys;
DROP TABLE projects;
DROP TABLE users;
