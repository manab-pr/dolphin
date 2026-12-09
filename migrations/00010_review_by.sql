-- +goose Up

-- review_by: the day by which someone should check the document again,
-- as YYYY-MM-DD, or empty for none.
alter table documents add column review_by text not null default '';
alter table proposals add column review_by text not null default '';

-- +goose Down
alter table proposals drop column review_by;
alter table documents drop column review_by;
