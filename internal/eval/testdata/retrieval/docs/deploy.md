# Deploying

## Pipeline

Every merge to main builds an image and runs the integration suite. A
release manager promotes the build from staging to production in the CI
dashboard. Production deploys need a green staging run from the last hour.

## Rollback

To undo a bad release, promote the previous build again from the CI
dashboard. Database migrations are not reverted automatically; write a
forward fix instead.

## Change freeze

No production deploys from December 20 to January 3, or on Fridays after
14:00. Emergency fixes need approval from the on-call lead.
