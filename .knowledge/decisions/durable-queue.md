---
type: Decision
title: Durable PostgreSQL worker claims
description: Photo and archive work is claimed from PostgreSQL with leases and fenced publication.
tags: [decision, queue, durability, worker, postgres]
timestamp: 2026-07-03T00:00:00Z
---

# Decision

The Go worker uses application-owned PostgreSQL rows for photo and archive work. Claims use `FOR UPDATE SKIP LOCKED`, a unique claim token and an expiry. A worker publishes only while its claim remains valid; another worker can reclaim an expired claim.

Photo processing retries operational errors with bounded backoff. Invalid image data can fail finally. Archive retries do not discard already sealed parts. A running archive keeps its snapshot when photos arrive and schedules another reconcile afterward; deletions and administrative invalidations fence the old revision.

`pixshar:adopt-legacy-jobs --legacy-drained` imports eligible historical pg-boss deliveries into the Go-owned queue after all legacy writers have stopped. The new worker does not use pg-boss as its queue.
