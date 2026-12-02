from base64 import b64encode
from pathlib import Path
from secrets import token_bytes, token_hex


def read_env(path):
    return dict(
        line.split("=", 1)
        for line in path.read_text().splitlines()
        if "=" in line and not line.startswith("#")
    )


def write_env(path, variables):
    with path.open("x", encoding="utf-8") as file:
        for name, value in variables.items():
            file.write(f"{name}={value}\n")
    path.chmod(0o600)


def main():
    root = Path(__file__).resolve().parents[2]
    scratch = root / "tmp"
    scratch.mkdir(exist_ok=True)
    legacy = read_env(root / ".env.example")
    legacy.update(
        NODE_ENV="development",
        API_HOST="127.0.0.1",
        BETTER_AUTH_SECRET=token_hex(32),
        GALLERY_ENCRYPTION_KEY=token_hex(32),
        S3_ENDPOINT="http://localhost:9000",
        S3_ACCESS_KEY="minioadmin",
        S3_SECRET_KEY="minioadmin",
        S3_PUBLIC_URL="http://localhost:9000/pixshar",
        S3_FORCE_PATH_STYLE="true",
        DOWNLOAD_DEBOUNCE_SECONDS="2",
        DOWNLOAD_MAX_WAIT_SECONDS="5",
        PROCESS_MIN_AGE_MS="0",
    )
    rust = read_env(root / "pixshar-rust/.env.example")
    rust.update(
        APP_KEY="base64:" + b64encode(token_bytes(32)).decode("ascii"),
        DATABASE_URL="postgres://pixshar:pixshar@127.0.0.1:5432/pixshar",
        PIXSHAR_LEGACY_API="http://127.0.0.1:13001",
    )
    for name in (
        "BETTER_AUTH_SECRET", "GALLERY_ENCRYPTION_KEY", "S3_ENDPOINT",
        "S3_BUCKET", "S3_REGION", "S3_FORCE_PATH_STYLE", "S3_ACCESS_KEY",
        "S3_SECRET_KEY",
    ):
        rust[name] = legacy[name]
    rust.pop("S3_PUBLIC_ENDPOINT", None)

    files = [
        (scratch / "baseline.env", legacy),
        (root / "pixshar-rust/.env", rust),
        (
            root / "pixshar-rust/.env.testing",
            {**rust, "DATABASE_URL": rust["DATABASE_URL"] + "_rust_test"},
        ),
    ]
    for path, _ in files:
        if path.exists():
            raise SystemExit(f"Fixture setup preserves the existing file {path}")
    for path, variables in files:
        write_env(path, variables)


if __name__ == "__main__":
    main()
