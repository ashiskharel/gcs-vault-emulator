# `gcs-vault-emulator`

A **16 MB, zero-CVE (`0C / 0H / 0M / 0L`), non-root distroless** local Google Cloud Storage (GCS) emulator written purely with Go 1.27's standard library.

Built as a clean, hardened alternative for local development and CI pipelines where heavy or root-running upstream emulators trigger Critical/High container vulnerability alerts.

## Features
- **Zero third-party Go dependencies** (`go.mod` stdlib only)
- **Distroless runtime** (`gcr.io/distroless/static-debian12:nonroot`, `USER nonroot:nonroot`)
- **Kernel-enforced path traversal protection** via Go's `os.OpenRoot`
- Supports bucket listing/creation (`/storage/v1/b`), object uploads (`POST /upload/storage/v1/b/{bucket}/o?name=...` and `PUT /{bucket}/{object}`), metadata/media downloads, immediate deletion (`DELETE`), and `/healthz`.

## Quick Start

```bash
docker build -t gcs-vault-emulator:latest .
docker run --rm --read-only --tmpfs /tmp:size=64m,noexec,nosuid --cap-drop=ALL \
  -p 127.0.0.1:4443:4443 -e DATA_DIR=/tmp/gcs-data gcs-vault-emulator:latest
```
