-- +goose Up

-- An invite lets one person join an org, or sign in again, with a code.
-- Only the SHA-256 of the code is stored.
create table invites (
    id         text primary key,
    org_id     text not null references orgs (id),
    email      text not null check (email = lower(email)),
    name       text not null,
    org_admin  integer not null default 0,
    project_id text references projects (id),
    role       text check (role in ('reader', 'contributor', 'approver', 'admin')),
    hash       blob not null unique check (length(hash) = 32),
    created_by text not null references users (id),
    created_at integer not null,
    expires_at integer not null,
    used_at    integer,
    used_by    text references users (id),
    revoked_at integer,
    check ((project_id is null) = (role is null))
);
create index invites_org_idx on invites (org_id, id);

-- +goose Down
drop table invites;
