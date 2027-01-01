# Pixshar Helm chart

This chart deploys the standalone Go application and a separate worker using the same container image. The application serves the React pages and API on port 8080 by default. Both processes use PostgreSQL and S3-compatible storage.

## Prerequisites

- Kubernetes, Helm 3 and an ingress controller or Gateway API implementation.
- An S3-compatible bucket and credentials, plus CORS permitting GET, HEAD and PUT from the public application origin.
- A PostgreSQL database. The chart supports an external connection secret or an optional single-replica bundled database.
- A published Pixshar image. The release workflow publishes `ghcr.io/<owner>/pixshar`.

## Configuration

Set `secrets.existingSecret` to a Kubernetes Secret containing `APP_KEY`, `BETTER_AUTH_SECRET`, `GALLERY_ENCRYPTION_KEY`, `ADMIN_EMAIL`, `ADMIN_PASSWORD`, `S3_ACCESS_KEY`, and `S3_SECRET_KEY`. `APP_KEY` is a stable `base64:`-prefixed 32-byte Laravel key. `GALLERY_ENCRYPTION_KEY` is 64 lowercase hexadecimal characters. For a test installation, the chart can create this Secret from the corresponding `secrets` values.

Set `config.webUrl` to the exact public HTTPS origin and configure the ingress host to match. `config.secureCookies` defaults to true. Set `config.s3Endpoint`, `config.s3Bucket`, `config.s3Region`, and `config.s3ForcePathStyle` for the provider. Set `config.s3PublicEndpoint` when the browser must use a different S3 endpoint from the application.

For an external database, set `externalDatabase.existingSecret` and, for a full connection URL, `externalDatabase.existingSecretUrlKey` (default `uri`). To assemble a connection from parts, set the URL key to an empty string and configure the host, port, database, username, and secret password key. For a disposable installation, `postgres.enabled=true` enables the bundled database.

```sh
helm install pixshar ./helm/pixshar \
  --set secrets.existingSecret=pixshar-secrets \
  --set externalDatabase.existingSecret=pixshar-db \
  --set config.webUrl=https://photos.example.com \
  --set config.s3Endpoint=https://storage.example.com \
  --set config.s3Bucket=pixshar \
  --set 'ingress.hosts[0].host=photos.example.com'
```

The web deployment runs the embedded migration and seed commands in an init container. The worker runs `pixshar:work`. Both need writable `/tmp`; the chart mounts an `emptyDir` for it. The ingress and HTTPRoute send both pages and API requests to the application service.

### Client addresses and request limits

Pixshar limits requests per client address and minute, such as five wrong gallery passwords and 120 gallery loads; the [main README](../../README.md#reverse-proxies-and-request-limits) lists them all. Requests reach the pods through your ingress controller or gateway, so until you name it, all guests share its address and one set of limits.

Set `config.trustedProxies` to the addresses or networks those proxies connect from, usually the cluster's pod network. The chart passes it on as `PIXSHAR_TRUSTED_PROXIES`:

```yaml
config:
  trustedProxies: "10.42.0.0/16"
```

Separate several entries with commas, and add any CDN or load balancer in front of the ingress. On the command line, escape the commas: `--set 'config.trustedProxies=10.42.0.0/16\,192.0.2.10'`. Use `"*"` only when nothing but the proxy can reach the application service. The controller itself must see the client's address; a `LoadBalancer` or `NodePort` service often needs `externalTrafficPolicy: Local` for that.

## Upgrading an existing installation

Preserve the existing database, object keys, public origin, administrator credentials, `BETTER_AUTH_SECRET`, and `GALLERY_ENCRYPTION_KEY`. Supply a stable `APP_KEY`.

For an existing Go installation's first usage-metering upgrade, follow the [first metering upgrade procedure](../../docs/usage-monitoring.md#first-metering-upgrade), including its paused Helm stages and cutover recovery point. Do not use a normal rolling upgrade for the initial snapshot.

When switching from the legacy runtime, back up and verify the database and bucket and drain old writers. Before starting Go workers, run `pixshar:migrate` and `pixshar:adopt-legacy-jobs --legacy-drained` against the drained database; the latter explicitly requires confirmation that old writers have stopped. If this switch also installs usage metering for the first time, follow the first metering procedure as well.

The former separate web image and web service are no longer used. Existing chart values for them and `ingress.apiDirectRouting` no longer select a backend. Review your image repository and ingress settings before the upgrade. The application and worker metrics listeners currently bind to loopback, so the former ServiceMonitor endpoints cannot scrape them; the worker's health checks run inside its container instead.

## Verification

`helm lint` and `helm template` can validate a chart without installing it. The chart's `helm test` hook checks the application service's `/up` endpoint after installation. These checks do not prove a live upgrade or validate a particular S3 provider.
