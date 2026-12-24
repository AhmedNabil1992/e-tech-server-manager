# Server Gate

One small container to run a Docker server from the browser:

- **Monitor** the host (CPU, memory, disk, network, disk I/O) and every container, with 7 days of history.
- **Control containers:** start, stop, restart, remove, live logs and details, plus Docker disk clean-up.
- **Connect domains to apps:** pick a container (or a host port or internal address) and a port. The gate writes the nginx vhost, checks it with `nginx -t`, reloads nginx, and gets a Let's Encrypt certificate that renews by itself.
- **Control nginx:** status, config test, reload, full `nginx -T` view and logs.
- **Alerts** by webhook (Slack, Discord, any JSON endpoint) or email: high CPU, memory or disk, crashed or unhealthy containers, and certificates about to expire.

## Footprint

Measured on Docker 29 with the stack running:

| | |
|---|---|
| Image | 17.6 MB (one Go binary on distroless) |
| Memory at idle | 5 to 13 MB (capped at 128 MB in compose) |
| CPU | about 0% between samples (host every 15 s, containers every 30 s) |
| Dependencies | Go standard library, `golang.org/x/crypto` |
| Storage | one `state.json` plus a gzipped metrics file; no database |

For comparison: Coolify idles at 500 MB or more and Dokploy at about 350 MB (both need 2 GB of RAM), and Dockge + Nginx Proxy Manager + Beszel together use roughly 250 to 300 MB.

## How it fits together

```
Internet ──► nginx :80/:443 ──► your containers (by name, on their Docker network)
               │   ▲
               │   └── the gate writes  gate.d/gate-<domain>.conf, runs nginx -t, reloads
               └────── /.well-known/acme-challenge/ ──► gate (answers Let's Encrypt)

gate ──► /var/run/docker.sock   containers, logs, stats, exec nginx -t
     ──► /host/proc, /host/root  host metrics (read-only)
```

- The gate only ever writes files named `gate-*.conf` in its own folder. Hand-written nginx configs are never touched.
- Every change is tested with `nginx -t` first. If nginx rejects it, the previous files are put back, and you see nginx's own error message.
- If nginx and a target container share no Docker network, the gate connects nginx to one of the container's networks. Upstreams are resolved per request, so one stopped container never stops nginx from starting.
- Before asking Let's Encrypt for a certificate, the gate checks that `http://<domain>/` actually reaches it. Wrong DNS shows up as a clear message instead of using up Let's Encrypt's rate limits.

## Install on a fresh server

Needs Docker with the Compose plugin, ports 80 and 443 open, and DNS A records pointing at the server.

```bash
git clone <this repo> server-gate && cd server-gate
./install.sh            # asks for the admin password, then starts the gate (and nginx if port 80 is free)
```

Then from your own computer:

```bash
ssh -L 7070:127.0.0.1:7070 you@your-server
# open http://localhost:7070 and sign in with GATE_ADMIN_USER / GATE_ADMIN_PASSWORD from .env
```

## Use an existing nginx

If nginx already runs in Docker (like `edge-nginx` in the Duobyte workspace), the gate drives it instead of starting its own:

```bash
./install.sh --nginx edge-nginx
```

Then make three one-time changes to that nginx and recreate it.

**1. Mount the gate's folders** (in that nginx's compose service):

```yaml
  edge-nginx:
    volumes:
      # ...existing mounts...
      - ./server-manager/state/vhosts:/etc/nginx/gate.d:ro
      - ./server-manager/state/certs:/etc/nginx/gate-certs:ro
```

**2. Include them** inside the `http { }` block of its `nginx.conf`, after the existing includes:

```nginx
    include /etc/nginx/gate.d/*.conf;
```

**3. Recreate nginx:** `docker compose up -d edge-nginx`.

The gate's **Nginx** page shows "Gate vhosts loaded: Yes" once this works. Nothing else changes: existing vhosts, certbot and deploy scripts keep working. A domain should be served either by a hand-written vhost or by the gate, not both. The domain form warns when a name is already used elsewhere.

## Give the gate its own address

Once you can sign in over the SSH tunnel:

1. In **Settings → Who can open the gate**, click **Add my IP** and save. The gate refuses a list that would lock you out.
2. In **Domains**, add `panel.example.com` → container `server-gate`, port `7070`, with HTTPS on. For a second lock at the nginx level, also put your IPs under "Only allow these IPs".
3. Open `https://panel.example.com`.

## Security

The gate holds the Docker socket, so **anyone who can sign in is effectively root on the server.** It is built around that:

- Sign-in is a username and password, set in `.env` (`GATE_ADMIN_USER`, `GATE_ADMIN_PASSWORD`, at least 12 characters). The gate stores only a bcrypt hash and re-applies `.env` at every start. Use a long random password: with no second factor, the password and the IP allowlist are the only locks. Keep `.env` readable only by root (`install.sh` sets it to 600).
- An IP allowlist (from `GATE_ALLOWED_IPS` plus the list in Settings) is checked before anything else. Only `/healthz` and the ACME challenge path are open to everyone.
- Failed sign-ins are limited to 8 per IP per 15 minutes. Sessions live in memory for 12 hours, so a restart signs everyone out.
- Changes require a custom header and a same-origin check (CSRF). Cookies are `HttpOnly` and `SameSite=Strict`. The UI is served with a strict Content-Security-Policy.
- Domain names, container names, IPs and ports are checked against strict patterns before they reach an nginx file. "Extra nginx directives" is the one free-form field, and `nginx -t` still checks it.
- The port is bound to `127.0.0.1` by default. Don't publish it to the internet: reach it through the SSH tunnel or through nginx.
- The container runs with a read-only filesystem, no Linux capabilities and `no-new-privileges`.

### Locked out?

Forgot the password, or want to change it: edit `GATE_ADMIN_PASSWORD` in `.env` on the server, then run `docker compose up -d`. The new password replaces the old one at start-up.

Allowlist lockout: set `GATE_ALLOWED_IPS=<your ip>` in `.env` and run `docker compose up -d`.

## Settings (`.env`)

| Variable | Default | Meaning |
|---|---|---|
| `COMPOSE_PROFILES` | `bundled` | `bundled` starts the gate's nginx. Empty when using an existing nginx. |
| `GATE_NGINX_CONTAINER` | `gate-nginx` | The nginx container the gate controls. |
| `GATE_NGINX_CERT_DIR` | `/etc/nginx/gate-certs` | Where that nginx sees the gate's certificates. |
| `GATE_ADMIN_USER` | `admin` | Admin username. |
| `GATE_ADMIN_PASSWORD` | required | Admin password, at least 12 characters. Wrap it in single quotes if it contains `$` or spaces. |
| `GATE_ALLOWED_IPS` | empty | IPs or CIDRs allowed to open the gate, comma separated. |
| `GATE_ACME_EMAIL` | empty | Contact for Let's Encrypt (optional). |
| `GATE_ACME_DIRECTORY` | Let's Encrypt production | Set to the staging URL to test. |
| `GATE_SAMPLE_INTERVAL` | `15s` | Host sampling rate (containers: twice this). |
| `GATE_BIND` / `GATE_PORT` | `127.0.0.1` / `7070` | Where the gate's own port is published. |
| `GATE_HTTP_PORT` / `GATE_HTTPS_PORT` | `80` / `443` | Ports of the bundled nginx. |
| `GATE_TRUSTED_PROXIES` | private ranges | Proxies whose `X-Forwarded-For` is believed. |

## Domain targets

| Target | nginx sends traffic to | Use for |
|---|---|---|
| Container | `http://<container-name>:<port>` on a shared Docker network | Apps in Docker (the usual case). Use the port the app listens on *inside* the container. |
| Host port | `http://<docker-gateway>:<port>` | An app running on the server outside Docker. It must listen on `0.0.0.0`, not `127.0.0.1`. |
| Address | `http://<ip-or-host>:<port>` | Anything else nginx can reach, such as another machine on a private network. |

## Develop

```bash
# Build and vet without a local Go install
docker run --rm -v "$PWD:/src" -w /src golang:1.26-alpine sh -c 'go vet ./... && go build ./cmd/gate'
```

Layout:

- `cmd/gate`: entry point
- `internal/docker`: minimal Engine API client
- `internal/metrics`: `/proc` reader and the history ring buffers
- `internal/nginx`: vhost templates, apply/test/rollback
- `internal/certs`: ACME (HTTP-01) issuance and renewal
- `internal/alerts`: rules, webhook and email
- `internal/server`: HTTP API and auth
- `web/static`: the UI (plain ES modules, no build step), embedded in the binary

## Known limits

- One admin account, password only (no two-factor).
- No wildcard certificates, because those need a DNS challenge.
- Compose stacks are shown and their containers controlled, but compose files are not edited from the gate.
- Alert history is kept in memory and clears on restart. Metric history survives restarts.
