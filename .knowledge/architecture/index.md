# Architecture

* [Frontend](frontend.md) - React and Inertia pages, Chakra UI v3, and i18n
* [Backend](backend.md) - Laravel Go HTTP application and PostgreSQL workers
* [Storage](storage.md) - S3-compatible object storage, presigned URLs, bucket layout
* [Auth](auth.md) - BetterAuth for admin, per-gallery JWT cookies for guests
* [Image Processing](image-processing.md) - durable PostgreSQL claims, ImageMagick worker, photo lifecycle
* [Archive Generation](archive-generation.md) - Multi-part ZIP streaming, FIFO build serialization, state machine
* [CI and Deployment](ci-cd.md) - exact-commit verification, release publication and opt-in Fly deployment
