-- +goose Up

-- Vectors for finding sections and notes by meaning. pgvector must be
-- available on the server (the pgvector/pgvector images and most managed
-- PostgreSQL services have it). If the hub's database user may not create
-- extensions, run "create extension vector;" as an administrator first.
create extension if not exists vector;

-- One vector per model and text. key is the hex SHA-256 of the text that
-- was embedded, so a text that does not change is embedded only once, even
-- when the search index is rebuilt. Vectors are stored at unit length.
create table embeddings (
    model     text not null,
    key       text not null,
    embedding vector not null,
    primary key (model, key)
);

alter table document_chunks add column embed_key text not null default '';
create index document_chunks_embed_key_idx on document_chunks (embed_key);

alter table notes add column embed_key text;
update notes set embed_key = encode(sha256(convert_to(text, 'UTF8')), 'hex');
alter table notes alter column embed_key set not null;
create index notes_embed_key_idx on notes (embed_key) where status = 'active';

-- Rebuild every org's search index when the hub next starts, so that each
-- section gets its key.
delete from knowledge_index_state;

-- +goose Down
delete from knowledge_index_state;
drop index notes_embed_key_idx;
alter table notes drop column embed_key;
drop index document_chunks_embed_key_idx;
alter table document_chunks drop column embed_key;
drop table embeddings;
