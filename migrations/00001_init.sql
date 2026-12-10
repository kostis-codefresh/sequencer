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
CREATE TABLE epics (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    project_id BIGINT NOT NULL REFERENCES projects (id),
    title      TEXT NOT NULL,
    content    TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX epics_project_id ON epics (project_id);

-- A spec belongs to at most one epic of its project (epic_id, unset when the
-- epic is deleted).
CREATE TABLE specs (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    project_id BIGINT NOT NULL REFERENCES projects (id),
    epic_id    BIGINT REFERENCES epics (id) ON DELETE SET NULL,
    title      TEXT NOT NULL,
    content    TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX specs_project_id ON specs (project_id);
CREATE INDEX specs_epic_id ON specs (epic_id);

-- Changes are markdown documents like epics. A change belongs to at most one
-- epic of its project (epic_id, unset when the epic is deleted) and links to
-- any number of specs of its project through change_specs.
CREATE TABLE changes (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    project_id BIGINT NOT NULL REFERENCES projects (id),
    epic_id    BIGINT REFERENCES epics (id) ON DELETE SET NULL,
    title      TEXT NOT NULL,
    content    TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX changes_project_id ON changes (project_id);
CREATE INDEX changes_epic_id ON changes (epic_id);

CREATE TABLE change_specs (
    change_id BIGINT NOT NULL REFERENCES changes (id) ON DELETE CASCADE,
    spec_id   BIGINT NOT NULL REFERENCES specs (id) ON DELETE CASCADE,
    PRIMARY KEY (change_id, spec_id)
);

CREATE INDEX change_specs_spec_id ON change_specs (spec_id);

-- events is the audit history shown on the Pulse page: who created, updated
-- or deleted a project, decision, spec, epic or change, and when. item_id has no
-- foreign key because the item may be deleted; title is its title (a
-- project's name) at the time of the event.
CREATE TABLE events (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    project_id BIGINT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('project', 'decision', 'spec', 'epic', 'change')),
    action     TEXT NOT NULL CHECK (action IN ('created', 'updated', 'deleted')),
    item_id    BIGINT NOT NULL,
    title      TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX events_project_id ON events (project_id, created_at DESC);

-- +goose Down
DROP TABLE IF EXISTS events;
DROP TABLE IF EXISTS change_specs;
DROP TABLE IF EXISTS changes;
DROP TABLE IF EXISTS specs;
DROP TABLE IF EXISTS epics;
DROP TABLE IF EXISTS decisions;
DROP TABLE IF EXISTS api_keys;
DROP TABLE IF EXISTS projects;
DROP TABLE IF EXISTS users;
