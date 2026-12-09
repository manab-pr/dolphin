-- +goose Up

-- A token with an idle limit stops working when it has not been used for
-- that long, whatever its expiry. Browser sessions have one. 0 means none.
alter table tokens add column idle_seconds integer not null default 0 check (idle_seconds >= 0);

-- +goose Down
alter table tokens drop column idle_seconds;
