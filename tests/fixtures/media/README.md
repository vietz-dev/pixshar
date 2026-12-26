# Synthetic format fixtures

Each file contains the same 32 × 32 solid blue square. The PNG was generated from
RGB pixels (8, 104, 194) with Python's zlib and standard PNG chunks. The JPEG and
HEIC were encoded from it using macOS ImageIO (`sips`). WebP was encoded using
`cwebp`. The HEIC bytes can also exercise the accepted `image/heif` upload MIME.

The orientation fixtures store a 96 × 48 image with red, green, blue and yellow
quadrants in reading order. Pillow added only Exif tag 274 to the two JPEGs.
Tag 2 mirrors horizontally. Tag 6 rotates 90° clockwise. macOS ImageIO (`sips`)
encoded the tagged JPEG to HEVC HEIF while retaining orientation 6 in Exif.
A 12-byte free box preserves item offsets while setting the ftyp size to 24
bytes for the legacy upload validator.
The worker tests sample the four output quadrants as well as both dimensions.
