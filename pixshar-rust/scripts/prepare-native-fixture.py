"""Write a new environment for one disposable Laravel Rust fixture stack."""
from argparse import ArgumentParser
from base64 import b64encode
from pathlib import Path
from secrets import token_bytes, token_hex


def main():
    parser = ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    parser.add_argument("--postgres", type=int, default=15432)
    parser.add_argument("--s3", type=int, default=19000)
    parser.add_argument("--s3-console", type=int, default=19001)
    parser.add_argument("--web", type=int, default=18085)
    parser.add_argument("--web-metrics", type=int, default=18385)
    parser.add_argument("--worker-metrics", type=int, default=18386)
    args = parser.parse_args()
    ports = (args.postgres, args.s3, args.s3_console, args.web, args.web_metrics, args.worker_metrics)
    if len(set(ports)) != len(ports) or not all(1024 <= p <= 65535 for p in ports):
        parser.error("Provide six distinct unprivileged ports")

    destination = args.directory.resolve()
    destination.mkdir(parents=True, mode=0o700, exist_ok=False)
    origin = f"http://localhost:{args.web}"
    s3 = f"http://localhost:{args.s3}"
    postgres = f"postgres://pixshar:pixshar@127.0.0.1:{args.postgres}"
    variables = {
        "APP_NAME": "Pixshar",
        "APP_ENV": "local",
        "APP_KEY": "base64:" + b64encode(token_bytes(32)).decode("ascii"),
        "APP_DEBUG": "false",
        "APP_URL": origin,
        "SERVER_HOST": "127.0.0.1",
        "SERVER_PORT": args.web,
        "PIXSHAR_SECURE_COOKIES": "false",
        "BETTER_AUTH_SECRET": token_hex(32),
        "GALLERY_ENCRYPTION_KEY": token_hex(32),
        "ADMIN_EMAIL": "admin@example.com",
        "ADMIN_PASSWORD": "changeme",
        "DB_CONNECTION": "postgres",
        "DATABASE_URL": f"{postgres}/pixshar",
        "PIXSHAR_TEST_DATABASE_URL": f"{postgres}/pixshar_rust_test",
        "CACHE_STORE": "database",
        "SESSION_DRIVER": "database",
        "LOG_CHANNEL": "stderr",
        "LOG_LEVEL": "info",
        "S3_ENDPOINT": s3,
        "S3_PUBLIC_ENDPOINT": s3,
        "S3_ACCESS_KEY": "minioadmin",
        "S3_SECRET_KEY": "minioadmin",
        "S3_BUCKET": "pixshar",
        "S3_REGION": "us-east-1",
        "S3_FORCE_PATH_STYLE": "true",
        "DOWNLOAD_DEBOUNCE_SECONDS": 2,
        "DOWNLOAD_MAX_WAIT_SECONDS": 5,
        "DOWNLOAD_MAX_PART_BYTES": 3000,
        "PIXSHAR_METRICS_PORT": args.web_metrics,
        "PIXSHAR_FIXTURE_WORKER_METRICS_PORT": args.worker_metrics,
        "PIXSHAR_FIXTURE_PG_PORT": args.postgres,
        "PIXSHAR_FIXTURE_S3_PORT": args.s3,
        "PIXSHAR_FIXTURE_S3_CONSOLE_PORT": args.s3_console,
        "PIXSHAR_TEST_WEB": origin,
        "PIXSHAR_TEST_API": origin,
        "PIXSHAR_TEST_S3_ENDPOINT": s3,
        "PIXSHAR_TEST_OPERATIONS": f"http://localhost:{args.web_metrics}",
        "PIXSHAR_FIXTURE_PATH": destination,
    }
    from shlex import quote

    with (destination / "environment").open("x") as output:
        for key, value in variables.items():
            output.write(f"export {key}={quote(str(value))}\n")
    (destination / "environment").chmod(0o600)
    print(destination / "environment")


if __name__ == "__main__":
    main()
