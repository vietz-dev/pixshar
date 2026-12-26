---
type: Decision
title: Graceful Shutdown & Deployments
description: Separate web and worker processes use direct S3 transfers and recoverable PostgreSQL claims.
tags: [decision, deployment, kubernetes, helm, availability]
timestamp: 2026-07-04T00:00:00Z
---

# Runtime

Browser uploads and downloads transfer directly to S3 using signed URLs. The web process issues URLs and serves metadata and SSE streams; interrupted streams must reconnect. The worker uses leased PostgreSQL claims, so another worker can recover work whose lease expires after an interrupted process.

The Go worker stops claiming new work after shutdown begins and waits for active operations. A progressing archive has no fixed ten-minute deadline, so deployment termination limits must account for potentially long jobs; an interrupted claim is fenced and later reclaimed. This behavior does not itself guarantee zero downtime or uninterrupted transfers.

The Helm chart retains opt-in `api.highAvailability` rollout and disruption settings. Validate ingress draining, replica capacity and termination behavior for the target environment before relying on them.
