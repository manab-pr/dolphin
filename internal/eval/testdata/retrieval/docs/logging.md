# Logging and metrics

## Logs

Log in JSON with a request ID on every line. Info for business events,
warn for recoverable problems, error when someone must act.

## Metrics

Expose Prometheus metrics for request rate, errors and latency on every
service. Dashboards live in Grafana under the team's folder.

## Personal data

Do not log email addresses, card numbers or tokens. Mask them before they
reach the logger.
