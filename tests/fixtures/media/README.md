# Synthetic format fixtures

Each file contains the same 32 × 32 solid blue square. The PNG was generated from
RGB pixels (8, 104, 194) with Python's zlib and standard PNG chunks. The JPEG and
HEIC were encoded from it using macOS ImageIO (`sips`). WebP was encoded using
`cwebp`. The HEIC bytes can also exercise the accepted `image/heif` upload MIME.
