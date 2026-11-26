-- +goose Up
create table orgs (
    id         uuid primary key,
    slug       text not null unique check (slug ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    name       text not null,
    created_at timestamptz not null
);

create table users (
    id          uuid primary key,
    org_id      uuid not null references orgs (id),
    email       text not null check (email = lower(email)),
    name        text not null,
    org_admin   boolean not null default false,
    created_at  timestamptz not null,
    disabled_at timestamptz,
    unique (org_id, email)
);

create table projects (
    id                        uuid primary key,
    org_id                    uuid not null references orgs (id),
    slug                      text not null check (slug ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    name                      text not null,
    require_distinct_approver boolean not null default true,
    created_at                timestamptz not null,
    unique (org_id, slug)
);

create table memberships (
    project_id uuid not null references projects (id),
    user_id    uuid not null references users (id),
    role       text not null check (role in ('reader', 'contributor', 'approver', 'admin')),
    created_at timestamptz not null,
    primary key (project_id, user_id)
);
create index memberships_user_idx on memberships (user_id);

-- Only the SHA-256 of a token secret is stored.
create table tokens (
    id           uuid primary key,
    user_id      uuid not null references users (id),
    kind         text not null check (kind in ('agent', 'human')),
    label        text not null,
    hash         bytea not null unique check (octet_length(hash) = 32),
    project_id   uuid references projects (id),
    created_at   timestamptz not null,
    expires_at   timestamptz,
    revoked_at   timestamptz,
    last_used_at timestamptz
);
create index tokens_user_idx on tokens (user_id);

-- Append-only. The hub never updates or deletes rows here.
create table audit_log (
    id            uuid primary key,
    occurred_at   timestamptz not null,
    org_id        uuid not null references orgs (id),
    actor_user_id uuid not null,
    token_id      uuid not null,
    token_kind    text not null,
    action        text not null,
    outcome       text not null check (outcome in ('ok', 'denied')),
    project_id    uuid,
    target_type   text not null default '',
    target_id     text not null default '',
    detail        jsonb not null default '{}',
    request_id    text not null default ''
);
create index audit_log_org_idx on audit_log (org_id, id desc);

-- +goose Down
drop table audit_log;
drop table tokens;
drop table memberships;
drop table projects;
drop table users;
drop table orgs;
