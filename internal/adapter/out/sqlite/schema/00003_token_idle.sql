-- +goose Up

-- idle_seconds: a token with an idle limit stops working when it has not
-- been used for that long, whatever its expiry. 0 means none.
-- session: the token is a web page session.
-- user_agent, created_from, last_used_from: the program that signed in
-- and the addresses the token was made and last used from.
alter table tokens add column idle_seconds integer not null default 0 check (idle_seconds >= 0);
alter table tokens add column session integer not null default 0 check (session in (0, 1));
alter table tokens add column user_agent text not null default '';
alter table tokens add column created_from text not null default '';
alter table tokens add column last_used_from text not null default '';

-- +goose Down
alter table tokens drop column last_used_from;
alter table tokens drop column created_from;
alter table tokens drop column user_agent;
alter table tokens drop column session;
alter table tokens drop column idle_seconds;
