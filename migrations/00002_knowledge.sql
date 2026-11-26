-- +goose Up

-- The search index is a copy of each org's knowledge at one revision. It is
-- rebuilt from the knowledge store whenever that moves on.
create table knowledge_index_state (
    org_id     uuid primary key references orgs (id),
    revision   text not null,
    indexed_at timestamptz not null
);

create table documents (
    id         uuid primary key,
    org_id     uuid not null references orgs (id),
    project_id uuid not null references projects (id),
    path       text not null,
    title      text not null,
    type       text not null,
    owner      text not null,
    tags       text[] not null,
    pinned     boolean not null,
    body       text not null,
    version    text not null,
    unique (project_id, path)
);
create index documents_org_idx on documents (org_id);

create table document_chunks (
    document_id uuid not null references documents (id) on delete cascade,
    project_id  uuid not null,
    ordinal     integer not null,
    title       text not null,
    heading     text not null,
    text        text not null,
    search      tsvector generated always as (
        setweight(to_tsvector('english', title), 'A') ||
        setweight(to_tsvector('english', heading), 'B') ||
        setweight(to_tsvector('english', text), 'C')
    ) stored,
    primary key (document_id, ordinal)
);
create index document_chunks_search_idx on document_chunks using gin (search);
create index document_chunks_project_idx on document_chunks (project_id);

create table notes (
    id                uuid primary key,
    org_id            uuid not null references orgs (id),
    project_id        uuid not null references projects (id),
    author_id         uuid not null references users (id),
    token_id          uuid not null,
    token_kind        text not null,
    token_label       text not null,
    text              text not null,
    tags              text[] not null,
    status            text not null check (status in ('active', 'dismissed', 'promoted')),
    created_at        timestamptz not null,
    status_changed_at timestamptz,
    status_changed_by uuid references users (id),
    search            tsvector generated always as (to_tsvector('english', text)) stored
);
create index notes_project_idx on notes (project_id, status, id desc);
create index notes_search_idx on notes using gin (search);

create table proposals (
    id                  uuid primary key,
    org_id              uuid not null references orgs (id),
    project_id          uuid not null references projects (id),
    kind                text not null check (kind in ('create', 'update', 'delete')),
    document_id         uuid not null,
    path                text not null,
    title               text not null,
    type                text not null,
    owner               text not null,
    tags                text[] not null,
    pinned              boolean not null,
    body                text not null,
    base_version        text not null,
    base_path           text not null,
    rationale           text not null,
    source_note_id      uuid references notes (id),
    proposed_by         uuid not null references users (id),
    proposed_token_id   uuid not null,
    proposed_token_kind text not null,
    created_at          timestamptz not null,
    status              text not null check (status in ('pending', 'approved', 'rejected', 'withdrawn')),
    reviewed_by         uuid references users (id),
    review_note         text not null default '',
    commit_revision     text not null default '',
    decided_at          timestamptz
);
create index proposals_project_idx on proposals (project_id, status, id desc);
create index proposals_document_idx on proposals (document_id);

-- +goose Down
drop table proposals;
drop table notes;
drop table document_chunks;
drop table documents;
drop table knowledge_index_state;
