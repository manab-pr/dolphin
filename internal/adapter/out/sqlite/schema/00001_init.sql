-- The SQLite schema mirrors the PostgreSQL one in /migrations. IDs are
-- UUID text, which sorts like the UUIDs themselves; times are Unix
-- microseconds in UTC; lists are JSON arrays.

-- +goose Up
create table orgs (
    id         text primary key,
    slug       text not null unique,
    name       text not null,
    created_at integer not null
);

create table users (
    id          text primary key,
    org_id      text not null references orgs (id),
    email       text not null check (email = lower(email)),
    name        text not null,
    org_admin   integer not null default 0,
    created_at  integer not null,
    disabled_at integer,
    unique (org_id, email)
);

create table projects (
    id                        text primary key,
    org_id                    text not null references orgs (id),
    slug                      text not null,
    name                      text not null,
    require_distinct_approver integer not null default 1,
    created_at                integer not null,
    unique (org_id, slug)
);

create table memberships (
    project_id text not null references projects (id),
    user_id    text not null references users (id),
    role       text not null check (role in ('reader', 'contributor', 'approver', 'admin')),
    created_at integer not null,
    primary key (project_id, user_id)
);
create index memberships_user_idx on memberships (user_id);

-- Only the SHA-256 of a token secret is stored.
create table tokens (
    id           text primary key,
    user_id      text not null references users (id),
    kind         text not null check (kind in ('agent', 'human')),
    label        text not null,
    hash         blob not null unique check (length(hash) = 32),
    project_id   text references projects (id),
    created_at   integer not null,
    expires_at   integer,
    revoked_at   integer,
    last_used_at integer
);
create index tokens_user_idx on tokens (user_id);

-- Append-only. The hub never updates or deletes rows here.
create table audit_log (
    id            text primary key,
    occurred_at   integer not null,
    org_id        text not null references orgs (id),
    actor_user_id text not null,
    token_id      text not null,
    token_kind    text not null,
    action        text not null,
    outcome       text not null check (outcome in ('ok', 'denied')),
    project_id    text,
    target_type   text not null default '',
    target_id     text not null default '',
    detail        text not null default '{}',
    request_id    text not null default ''
);
create index audit_log_org_idx on audit_log (org_id, id);

-- The search index is a copy of each org's knowledge at one revision.
create table knowledge_index_state (
    org_id     text primary key references orgs (id),
    revision   text not null,
    indexed_at integer not null
);

create table documents (
    id         text primary key,
    org_id     text not null references orgs (id),
    project_id text not null references projects (id),
    path       text not null,
    title      text not null,
    type       text not null,
    owner      text not null,
    tags       text not null,
    pinned     integer not null,
    body       text not null,
    version    text not null,
    unique (project_id, path)
);
create index documents_org_idx on documents (org_id);

-- Sections of documents, searched by word. Rows are replaced together with
-- their documents. Weights in queries rank title above heading above text.
create virtual table document_chunks using fts5 (
    title, heading, text,
    document_id unindexed, project_id unindexed, ordinal unindexed,
    tokenize = 'porter unicode61'
);

-- The embedding key of each section, by the section's rowid in
-- document_chunks, which cannot be indexed by anything but its words.
create table chunk_keys (
    chunk_rowid integer primary key,
    org_id      text not null,
    project_id  text not null,
    embed_key   text not null
);
create index chunk_keys_org_idx on chunk_keys (org_id);
create index chunk_keys_project_idx on chunk_keys (project_id);
create index chunk_keys_embed_key_idx on chunk_keys (embed_key);

-- Vectors for finding sections and notes by meaning, one per model and
-- text. key is the hex SHA-256 of the text that was embedded; embedding
-- holds little-endian float32s at unit length.
create table embeddings (
    model     text not null,
    key       text not null,
    embedding blob not null,
    primary key (model, key)
) without rowid;

create table notes (
    id                text primary key,
    org_id            text not null references orgs (id),
    project_id        text not null references projects (id),
    author_id         text not null references users (id),
    token_id          text not null,
    token_kind        text not null,
    token_label       text not null,
    text              text not null,
    tags              text not null,
    status            text not null check (status in ('active', 'dismissed', 'promoted')),
    created_at        integer not null,
    status_changed_at integer,
    status_changed_by text references users (id),
    embed_key         text not null
);
create index notes_project_idx on notes (project_id, status, id);
create index notes_embed_key_idx on notes (embed_key) where status = 'active';

-- The words of each note, for search. A note's text never changes.
create virtual table notes_search using fts5 (
    text, note_id unindexed,
    tokenize = 'porter unicode61'
);

create table proposals (
    id                  text primary key,
    org_id              text not null references orgs (id),
    project_id          text not null references projects (id),
    kind                text not null check (kind in ('create', 'update', 'delete')),
    document_id         text not null,
    path                text not null,
    title               text not null,
    type                text not null,
    owner               text not null,
    tags                text not null,
    pinned              integer not null,
    body                text not null,
    base_version        text not null,
    base_path           text not null,
    rationale           text not null,
    source_note_id      text references notes (id),
    proposed_by         text not null references users (id),
    proposed_token_id   text not null,
    proposed_token_kind text not null,
    created_at          integer not null,
    status              text not null check (status in ('pending', 'approved', 'rejected', 'withdrawn')),
    reviewed_by         text references users (id),
    review_note         text not null default '',
    commit_revision     text not null default '',
    decided_at          integer
);
create index proposals_project_idx on proposals (project_id, status, id);
create index proposals_document_idx on proposals (document_id);

-- +goose Down
drop table proposals;
drop table notes_search;
drop table notes;
drop table document_chunks;
drop table documents;
drop table knowledge_index_state;
drop table audit_log;
drop table tokens;
drop table memberships;
drop table projects;
drop table users;
drop table orgs;
