-- +goose Up

-- The hub cuts an audit event's target to 200 bytes before it records it.
-- This is the backstop if some path ever forgets to. "not valid" leaves the
-- rows written before the hub did that as they are.
alter table audit_log
    add constraint audit_log_target_id_len check (octet_length(target_id) <= 512) not valid;

-- For removing events older than DOLPHIN_AUDIT_RETENTION_DAYS.
create index audit_log_occurred_idx on audit_log (occurred_at);

-- +goose Down
drop index audit_log_occurred_idx;
alter table audit_log drop constraint audit_log_target_id_len;
