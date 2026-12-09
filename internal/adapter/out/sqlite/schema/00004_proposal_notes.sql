-- +goose Up

-- more_note_ids: the notes a proposal promotes besides source_note_id,
-- when one document is made from several notes. A JSON list of ids.
alter table proposals add column more_note_ids text not null default '[]';

-- +goose Down
alter table proposals drop column more_note_ids;
