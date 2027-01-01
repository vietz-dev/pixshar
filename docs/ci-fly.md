# CI and Fly deployment

Every pull request runs the full gate on its merge commit using disposable PostgreSQL, Silo and Stripe mock. It receives no production credentials. There are no hosted pull-request previews. A push to main runs the same gate on that exact commit. The image used for the worker-memory check is retained by that run and loaded without rebuilding. Release-please continues to create releases; a release resolves its new tag to its commit, runs the same gate in the release workflow, and publishes that tested image and the Helm chart to GHCR. It does not depend on a tag event from `GITHUB_TOKEN`.

## Local fallback

Use Linux with Go 1.27.5, Node 26.8.1, Bun 1.4.4, Helm 3.22.1, Docker Compose, Chromium, Python 3, and ImageMagick with JPEG, PNG, WebP, and HEIF support. Resolve `pixshar-ci.localhost` to loopback. Install the same OS packages and Playwright Chromium dependencies shown in `.github/workflows/verify.yml`. Ports 35432 (PostgreSQL), 39000 (Silo), 31211 (Stripe mock), and 38100 (web server) must be free. Run from a clean checkout of the exact commit:

```sh
export PIXSHAR_CI_PROJECT=pixshar-ci-local
export PIXSHAR_CI_IMAGE=pixshar-ci-local
scripts/ci-gate.sh all
```

The script installs locked dependencies, runs lint and formatting, checks photo privacy on disposable Garage, builds the frontend and app, starts disposable services, runs race and worker tests, builds and tests the production image under the 512 MiB worker envelope, runs the API and browser suites serially with a fresh web process, and lints and renders Helm. Its exit trap removes its Compose project and volumes. Do not point the fixture variables or this Compose project at an existing installation. Individual stages are available through `scripts/ci-gate.sh`; they are the same commands the hosted workflow invokes. A failed gate is not a billing exception and must not be bypassed.

## Activation prerequisites

Deployment is disabled unless the repository variable `FLY_DEPLOY_ENABLED` is exactly `true`. Before enabling it, configure the GitHub `production` environment to accept only protected main, and require any appropriate reviewers. Configure `FLY_APP_NAME`, `FLY_SMOKE_URL`, and `FLY_BASELINE_DIGEST` as variables. The baseline is the complete `registry.fly.io/<app>@sha256:<digest>` reference of an independently verified known-good image already running on the web and worker Machines. Keep the app-scoped, expiring `FLY_API_TOKEN` and dedicated smoke-administrator credentials `FLY_SMOKE_ADMIN_EMAIL` and `FLY_SMOKE_ADMIN_PASSWORD` as production-environment secrets. Rotate the deploy token before expiry. Runtime database, storage, and encryption credentials remain in Fly, not CI.

Activation, target inventory, costs, initial known-good image, private storage behavior, and hosted recovery proof are separate operational work. Do not enable the switch until those checks are complete. The smoke account must be approved for creating and deleting its own temporary gallery; each check attempts cleanup even on failure. Failure to clean up is a failed check and requires manual investigation. The smoke URL must address the same app and use HTTPS. The smoke creates a private disposable gallery, verifies its guard and unlock, uploads a photo through a signed URL, waits for worker processing and an archive, downloads the archive, and removes the gallery. It does not replace independent cross-region revocation or rollback testing.

Deployments serialize without interrupting an active rollout. A waiting run skips itself when a newer main commit has already passed the gate. The production job checks the retained image's commit, archive checksum, and image ID, records the previous known-good digest, pushes the tested image to the app registry, and deploys the resulting digest. It records the candidate and previous digest in the job summary. Only a rollout followed by the health and media smoke is kept as a known-good deployment record. Records expire after 90 days; retain a verified baseline separately before they expire. Missing or inconsistent prior state blocks a rollout.

## Failed rollout and recovery

1. Leave deployment disabled or held. Treat a failed migration, unhealthy Machine, failed smoke, interrupted rollout, missing record, or mixed running digests as an incident. Record the candidate commit and digest, previous known-good digest, Machine state, and the migration result from the run. Do not retry blindly.
2. Determine which migrations ran and whether the previous image can read and write the current schema. A prior image digest does not undo migrations, object deletion, or writes accepted after rollout. Stop writers if needed, preserve logs, and identify the recovery point.
3. If the schema and data are confirmed backward-compatible, redeploy the recorded previous digest with the existing Fly configuration, then verify web and worker health, private-gallery access, signed media, archive processing, and cleanup. Otherwise use the rehearsed, matched database and object-storage restore or forward repair; reconcile writes made after the recovery point. Do not run legacy adoption without a verified backup and drained writers.
4. Independently confirm the recovered digest and smoke journeys, retain the evidence, and update the baseline before re-enabling deployment. Any actual production action requires the installation owner's approval and operational access.
