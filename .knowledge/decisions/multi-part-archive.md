---
type: Decision
title: Multi-part archive generation
description: Split large galleries into stable ZIP parts and build them with bounded memory and temporary disk.
tags: [decision, archive, zip, memory]
timestamp: 2026-07-03T00:00:00Z
---

# Decision

Split a gallery into individually downloadable ZIP parts with a default target of 2 GiB. Smaller parts limit the work a guest repeats after an interrupted download. A single photo larger than the target gets its own part, so the target is not an absolute per-file guarantee.

The Go worker fetches photo objects one at a time and writes a store-mode ZIP to temporary disk. It then uploads the file, using multipart upload above 16 MiB. This bounds in-memory buffering but requires temporary disk proportional to a part. Each worker runs one archive build at a time; replicas can claim different jobs concurrently.

# Stable membership

New photos are assigned to new sealed parts rather than moving existing photos. A rebuild preserves the part index and membership where possible; deletion removes the deleted photo from the affected part. A membership signature identifies its content, while a generation and unique key distinguish physical rebuilds. The old object remains available until its replacement is published and later cleanup runs.

## Update, 27 December 2026

Photo deletion now revokes affected archive objects before reporting success, rather than retaining them until replacement. Verified unaffected parts remain available while rebuilding. This requires strong read-after-delete consistency from the object store.

See [Archive Generation](/architecture/archive-generation.md) and [Download Jobs](/data-model/download-jobs.md).
