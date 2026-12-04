# API errors

## Format

Errors are JSON objects with a machine-readable code and a human message.
Never return stack traces to clients.

## Status codes

Validation failures return 422, missing resources 404, and conflicts such
as a stale version 409. Use 503 with Retry-After when a dependency is down.
