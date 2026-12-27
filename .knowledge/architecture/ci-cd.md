---
type: Architecture
title: CI and deployment
description: Exact-commit verification, release publication and opt-in Fly deployment.
tags: [ci, deployment, fly]
---

# Verification and publication

Pull requests and main use the reusable verification workflow and the same commands as the local fallback. Verification runs against disposable PostgreSQL and Silo and includes the production-image worker memory check. Trusted main and release runs retain the tested image with its commit, image ID and archive checksum. Release-please resolves its created tag, verifies that exact commit in the release workflow and publishes the retained image and Helm chart to GHCR.

# Fly deployment

Fly deployment is disabled by default and belongs to a protected production environment. An app-scoped deploy token reaches only that job. Deployments serialize, skip when a newer main commit has already verified, and promote the retained image by registry digest. A disposable health and media journey must pass before the candidate is recorded as known good. The prior digest and schema compatibility govern recovery; rolling back an image alone does not reverse database or storage changes. See [CI and Fly deployment](../../docs/ci-fly.md) for activation prerequisites and recovery.
