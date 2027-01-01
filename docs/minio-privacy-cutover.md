# Existing MinIO and Silo photo buckets: privacy cutover

Older Pixshar initializers could set the whole photo bucket to anonymous download. Upgrading does not necessarily remove an existing bucket policy. This is an operator-run procedure, not a startup migration. It changes no live installation without separate operator approval. Garage is not covered.

## Inspect first, without writes

1. Identify the installation, provider and version, bucket, endpoint, policy owner, public routes, CDN and caches. Confirm that the endpoint and bucket are the ones Pixshar actually uses. Stop if the target or ownership is uncertain. Keep the application origin, gallery URLs and slugs, sessions, secrets, object keys, signing endpoint, signer permissions and CORS unchanged.
2. Using the provider's authorized administrative tooling, export the **complete** bucket policy to a securely retained file, with its source, time and version or fingerprint. For MinIO/Silo, `mcli anonymous get-json ALIAS/BUCKET` reads the policy; protect the output as sensitive operational information. Confirm a successful response and distinguish the provider's explicit no-policy result from authentication, connectivity, parsing or other errors. An unreadable policy is not an empty policy. Inspect the complete saved document, not only the CLI's preset label.
3. Identify existing original, rendition and archive objects and retain a valid signed GET URL and its expiry, without publishing it. Test signed access and record the checksum of a known original. Check unsigned GET, HEAD and bucket listing through the actual public endpoint. A failed signed baseline stops the procedure. A private bucket requires no policy mutation; still investigate any public access through other routes.
4. Identify and disable old initializers, deployment jobs or other automation that could restore anonymous access, under the installation's normal change control. Current Compose only creates the bucket; do not add a policy mutation to startup. Check other public grants, proxies and caches separately.

If the full policy is exactly the legacy whole-bucket download-only preset, with no other grants or statements, it is eligible for the narrowly scoped removal below. The legacy preset observed in the disposable Silo test grants anonymous `s3:GetBucketLocation`, `s3:ListBucket` and `s3:GetObject` on the bucket and its objects. Compare principals, actions, resources, conditions and every statement, not just those action names. Provider versions may represent policies differently; if equivalence is not certain, stop. Custom, mixed, unreadable, unexpectedly absent or concurrently changed policy requires the installation operator and policy owner to review a minimal provider-specific change preserving unrelated permissions; do not apply the command below to it.

## Prepare and change

Ask owners to replace known unsigned storage links in messages, embeds and integrations with their existing password-protected gallery links, and announce the cutoff to affected recipients. Logs can help identify callers but cannot prove no other links were shared. If ongoing exposure is confirmed, contain it promptly and notify owners; do not extend exposure while waiting for replies. Previously downloaded copies cannot be recalled.

Obtain the installation operator's explicit approval for this specific bucket and policy change. Immediately before changing it, re-read and compare the entire policy with the securely saved version and reconfirm the target. Stop on any difference or uncertainty for operator and policy-owner review. Coordinate other policy writers so no one can change it between comparison and removal; if exclusive coordination cannot be assured, stop. For the verified exact legacy preset only, the operator may run:

```sh
mcli anonymous set none ALIAS/BUCKET
```

This removes the bucket anonymous policy, not just one statement: it must never be used on a mixed policy. Re-read the full policy and verify the outcome. Do not add a blanket deny that blocks signed requests, a public fallback, or a redirect that signs arbitrary object keys.

## Verify at the public endpoint

Bypass caches using an operator-controlled method that actually reaches the origin; do not assume a query parameter bypasses every cache. Check unsigned GET and HEAD for known original, rendition and archive objects and unsigned listing: none may return private content. Purge operator-controlled caches that served the content and repeat through the normal public route. Confirm the pre-cutover signed GET still works before its expiry, fresh signed reads work, and original bytes match the recorded checksum. Existing URLs depend on their endpoint, credentials, permissions, object and expiry; reopening an eligible gallery yields fresh links.

Use the unchanged gallery URL to verify an existing valid session, a new password unlock and fresh media access. Verify an unauthorized session cannot obtain media links. Complete a real browser upload through processing and viewing, including the browser-to-storage CORS path. Recheck unsigned denial and signed access after a storage restart under the operator's maintenance procedure. Record each result; do not declare success on missing or failing checks.

If any post-change check misses, stop and have the installation operator repair or isolate access, including signer permissions, CORS or caches as appropriate. Do not restore anonymous access as a troubleshooting shortcut. Any deliberate reopening is a separate, explicitly authorized privacy decision.

## Disposable rehearsal

Run the [rehearsal](../scripts/rehearse-minio-privacy.sh) from the repository root on a machine with Docker, curl and Python 3. It creates a disposable Silo container and bucket using the same pinned image as Compose and `tests/fixtures/media/parity.jpg`; it never targets an installation. It verifies unsigned object read and listing under the old preset, removes that preset, restarts Silo, and checks denial, the same and a fresh signed GET and the original bytes. Its results do not prove a live installation's policy, proxies, CORS, sessions or browser upload; those require the operator checks above.
