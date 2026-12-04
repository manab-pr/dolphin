# Testing

## Unit tests

Test behaviour through public functions. Table-driven tests are the
default in Go.

## Integration tests

Integration tests run against real PostgreSQL in a container, never
against mocks of the database.

## Flaky tests

A test that fails without a code change is quarantined the same day and
fixed or deleted within a week.
