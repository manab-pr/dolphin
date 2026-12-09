-- +goose Up

-- more_note_ids: the notes a proposal promotes besides source_note_id,
-- when one document is made from several notes.
alter table proposals add column more_note_ids uuid[] not null default '{}';

-- +goose Down
alter table proposals drop column more_note_ids;
