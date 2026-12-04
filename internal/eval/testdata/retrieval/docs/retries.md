# Retries and timeouts

## Backoff

Retry idempotent calls with exponential backoff and full jitter, starting
at 100 ms and capped at 5 s. Give up after five attempts.

## Timeouts

Every outbound HTTP call sets a deadline. The default is two seconds for
internal services and ten for payment providers.

## Idempotency

Payment requests carry an idempotency key so that a retried charge is
never applied twice.
