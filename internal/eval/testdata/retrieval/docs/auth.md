# Authentication

## Tokens

Services authenticate users with short-lived JWTs signed by the identity
service. Access tokens live fifteen minutes; refresh tokens thirty days.

## Secrets

Secrets live in Vault. Never commit them, and never log them; rotate any
secret that appears in a log.

## Service accounts

Machine-to-machine calls use mutual TLS with certificates issued per
service, renewed automatically every month.
