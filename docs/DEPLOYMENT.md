# Self-Hosting & Production Deployment Guide — aptask

This guide covers deploying `aptask-server` in production with Docker Compose, enabling HTTPS (required for installable PWA & Web Push notifications), configuring optional Cloudflare R2 / S3 storage & Litestream continuous SQLite replication, and installing the `aptask` CLI daemon on developer workstations.

---

## 1. 30-Second Quick Start (Zero Cloud Dependencies)

Out of the box, `aptask-server` runs as a single minimal Alpine container (`~9 MB`) using embedded SQLite (WAL mode) and local disk storage (`/data/uploads`) on a persistent Docker volume.

```bash
cd deploy
cp .env.example .env
# Edit .env: set APTASK_ADMIN_EMAIL, APTASK_ADMIN_PASSWORD, and APTASK_BASE_URL

docker compose up -d
```

Verify health:

```bash
curl -s http://localhost:8080/api/health
# {"commit":"...","db":"ok","push_enabled":true,"service":"aptask-server","status":"ok","storage":"local",...}
```

### Using the Prebuilt Multi-Arch Image (GHCR)

Tagged releases (`v*`) automatically publish multi-architecture (`linux/amd64`, `linux/arm64`) images to GitHub Container Registry. Set `APTASK_IMAGE` in `deploy/.env` to skip building from source on your server:

```env
APTASK_IMAGE=ghcr.io/kayalardanmehmet/aptask-server:latest
```

Then pull and start:

```bash
docker compose pull
docker compose up -d
```

---

## 2. HTTPS Reverse Proxy (Required for PWA & Web Push)

Mobile PWA installation, `Secure` session cookies, WebSocket upgrades (`/api/ws/client`, `/api/ws/worker`), and VAPID Web Push notifications require HTTPS. Set `APTASK_BASE_URL=https://tasks.example.com` in `deploy/.env` (which automatically enables `Secure` cookies).

### Caddy Example (Automatic TLS)

```caddyfile
tasks.example.com {
    reverse_proxy 127.0.0.1:8080
}
```

Caddy automatically handles HTTPS certificates and WebSocket (`Upgrade` / `Connection`) proxying.

### Nginx Example

```nginx
server {
    listen 443 ssl http2;
    server_name tasks.example.com;

    # TLS certificates (e.g. Certbot / Let's Encrypt)
    ssl_certificate     /etc/letsencrypt/live/tasks.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/tasks.example.com/privkey.pem;

    client_max_body_size 25M;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        # WebSocket support
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_read_timeout 3600s;
    }
}
```

---

## 3. Optional S3 / Cloudflare R2 Attachments & Litestream Backups

### S3 / Cloudflare R2 Attachment Storage

To store uploaded screenshots and task attachments in Cloudflare R2, AWS S3, or MinIO instead of `/data/uploads`, update `deploy/.env`:

```env
APTASK_STORAGE_DRIVER=s3
S3_ENDPOINT=https://<account-id>.r2.cloudflarestorage.com
S3_REGION=auto
S3_BUCKET_NAME=aptask-storage
S3_ACCESS_KEY_ID=<your-access-key>
S3_SECRET_ACCESS_KEY=<your-secret-key>
```

### Continuous SQLite Replication with Litestream (`backup` profile)

Start the optional Litestream sidecar alongside `aptask-server` to stream SQLite WAL frames continuously to S3 / Cloudflare R2:

```bash
cd deploy
docker compose --profile backup up -d
```

### Disaster Recovery Restore (`restore` profile)

When migrating to a fresh server or recovering onto an empty Docker volume, restore the database **before** starting `aptask-server`:

```bash
cd deploy
docker compose --profile restore run --rm litestream-restore
docker compose --profile backup up -d
```

The `litestream-restore` service runs with `-if-db-not-exists -if-replica-exists`, so it safely restores `/data/aptask.db` only if the volume is empty.

---

## 4. Installing & Running the `aptask` CLI Worker

### Option A: One-Line Installer (macOS & Linux `amd64`/`arm64`)

```sh
curl -fsSL https://raw.githubusercontent.com/kayalardanmehmet/aptask/main/scripts/install.sh | sh
```

### Option B: Download from GitHub Releases

Download the `tar.gz` archive matching your OS/architecture from the [Releases](https://github.com/kayalardanmehmet/aptask/releases) page, verify against `checksums.txt`, and place `aptask` in your `PATH`.

### Option C: Build from Source

```bash
make install-cli
```

### Updating the CLI

Once installed from a release build, update `aptask` in place (with SHA256 verification and automatic background service restart if running):

```bash
aptask update          # or: aptask upgrade
aptask update --check  # check without installing
```

### Workstation Onboarding

1. Mint a worker token in the `aptask` Web UI under **Workers -> New Worker**.
2. Authenticate your workstation:
   ```bash
   aptask login --server https://tasks.example.com --token apt_wrk_...
   ```
3. Bind each local git repository you want this workstation to process:
   ```bash
   cd /path/to/your-repo
   aptask init
   ```
4. Install the background OS daemon (`launchd` on macOS, `systemd --user` on Linux):
   ```bash
   aptask service install
   aptask service status
   aptask service logs -f
   ```

> [!TIP]
> **Unattended AI CLI Authentication:**
> - For **`agy`**, sign in once with `agy login`.
> - For **`claude`**, if running long-lived unattended daemons, generate a long-lived token with `claude setup-token` and export `CLAUDE_CODE_OAUTH_TOKEN` in your workstation environment (or run `claude auth login` if your interactive OAuth session expires).

---

## 5. End-to-End Verification

To verify the full Docker + CLI + Git Worktree + AI Runner lifecycle locally:

```bash
# Verify Docker production image, healthcheck, caching, and restart persistence
./scripts/e2e_verify.sh --docker-only

# Run live end-to-end verification with agy and/or claude
./scripts/e2e_verify.sh --runners agy
./scripts/e2e_verify.sh --runners agy,claude
```
