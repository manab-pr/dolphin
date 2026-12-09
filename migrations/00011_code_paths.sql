-- +goose Up

-- code_paths: the places in the code a document describes.
alter table documents add column code_paths text[] not null default '{}';
alter table proposals add column code_paths text[] not null default '{}';

-- A flag says that code a document describes was reported as changed
-- since the document was last checked. It is kept apart from documents,
-- which are rebuilt from the knowledge history.
create table document_flags (
    document_id uuid primary key,
    project_id  uuid        not null references projects (id),
    flagged_at  timestamptz not null,
    ref         text        not null,
    paths       text[]      not null
);
create index document_flags_project_idx on document_flags (project_id);

-- +goose Down
drop table document_flags;
alter table proposals drop column code_paths;
alter table documents drop column code_paths;
