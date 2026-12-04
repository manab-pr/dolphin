-- +goose Up

-- An invite lets one person join an org, or sign in again, with a code.
-- Only the SHA-256 of the code is stored.
create table invites (
    id         uuid primary key,
    org_id     uuid not null references orgs (id),
    email      text not null check (email = lower(email)),
    name       text not null,
    org_admin  boolean not null default false,
    project_id uuid references projects (id),
    role       text check (role in ('reader', 'contributor', 'approver', 'admin')),
    hash       bytea not null unique check (octet_length(hash) = 32),
    created_by uuid not null references users (id),
    created_at timestamptz not null,
    expires_at timestamptz not null,
    used_at    timestamptz,
    used_by    uuid references users (id),
    revoked_at timestamptz,
    check ((project_id is null) = (role is null))
);
create index invites_org_idx on invites (org_id, id desc);

-- +goose Down
drop table invites;
