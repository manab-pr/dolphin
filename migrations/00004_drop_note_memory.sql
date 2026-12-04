-- +goose Up

-- Notes are no longer copied to Mem0; the hub embeds them itself.
drop index notes_memory_stale_idx;
drop index notes_memory_pending_idx;
alter table notes drop column memory_ref;

-- +goose Down
alter table notes add column memory_ref text;
create index notes_memory_pending_idx on notes (id) where status = 'active' and memory_ref is null;
create index notes_memory_stale_idx on notes (id) where status <> 'active' and memory_ref is not null;
