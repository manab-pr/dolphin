-- +goose Up

-- sso_issuer and sso_subject: who the single sign-on provider says the
-- user is, kept from their first sign-in. Later sign-ins are matched on
-- them and not on the email address, which a provider can give to
-- someone else. Empty for a user who has not signed in that way.
alter table users add column sso_issuer text not null default '';
alter table users add column sso_subject text not null default '';
create unique index users_sso on users (org_id, sso_issuer, sso_subject) where sso_subject <> '';

-- +goose Down
drop index users_sso;
alter table users drop column sso_subject;
alter table users drop column sso_issuer;
