-- +goose Up

-- memory_ref is the id of the note's copy in the semantic memory (Mem0), or
-- null when it has none. Active notes without one are copied in; notes that
-- are no longer active but still have one are removed from the memory.
alter table notes add column memory_ref text;

create index notes_memory_pending_idx on notes (id) where status = 'active' and memory_ref is null;
create index notes_memory_stale_idx on notes (id) where status <> 'active' and memory_ref is not null;

-- +goose Down
drop index notes_memory_stale_idx;
drop index notes_memory_pending_idx;
alter table notes drop column memory_ref;
