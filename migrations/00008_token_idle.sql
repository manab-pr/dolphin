-- +goose Up

-- idle_seconds: a token with an idle limit stops working when it has not
-- been used for that long, whatever its expiry. 0 means none.
-- session: the token is a web page session, which needs a recent sign-in
-- for dangerous actions.
-- user_agent, created_from, last_used_from: the program that signed in
-- and the addresses the token was made and last used from, so that people
-- can spot a token that is used from somewhere it should not be.
alter table tokens
    add column idle_seconds   bigint  not null default 0 check (idle_seconds >= 0),
    add column session        boolean not null default false,
    add column user_agent     text    not null default '',
    add column created_from   text    not null default '',
    add column last_used_from text    not null default '';

-- +goose Down
alter table tokens
    drop column idle_seconds,
    drop column session,
    drop column user_agent,
    drop column created_from,
    drop column last_used_from;
