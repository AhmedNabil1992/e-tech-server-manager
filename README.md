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
| Image | about 20 MB (one Go binary on distroless) |
| Memory at idle | 5 to 13 MB (capped at 128 MB in compose) |
| CPU | about 0% between samples (host every 15 s, containers every 30 s) |
| Dependencies | Go standard library, `golang.org/x/crypto`, `golang.org/x/term` |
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

## Install

Needs Docker with the Compose plugin, ports 80 and 443 open, and DNS A records pointing at the server. No git clone: everything ships inside the image `ghcr.io/magdyelsayyad/server-gate` (linux/amd64 and linux/arm64).

```bash
sudo mkdir -p /opt/server-gate
sudo docker run --rm -it \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v /opt/server-gate:/out \
  ghcr.io/magdyelsayyad/server-gate setup -bundled
cd /opt/server-gate && sudo docker compose up -d
```

`setup` writes `docker-compose.yml`, `nginx.conf`, `.env` and the `state/` folder, and asks for the admin password (press Enter to generate one). `-bundled` makes the gate run its own nginx (`gate-nginx`) on ports 80 and 443. See "Standalone install" below for every step. For a non-interactive install, pass the password with `-e GATE_ADMIN_PASSWORD=...` (leave out `-it`). Running `setup` again never touches `.env`, and only replaces the other files with `-force`.

Then from your own computer:

```bash
ssh -L 7070:127.0.0.1:7070 you@your-server
# open http://localhost:7070 and sign in with GATE_ADMIN_USER / GATE_ADMIN_PASSWORD from .env
```

### Open the gate directly on a port (no SSH tunnel)

Add `-port <n>` to `setup` to open the gate at `http://<server-ip>:<n>` from any browser:

```bash
sudo docker run --rm -it \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v /opt/server-gate:/out \
  ghcr.io/magdyelsayyad/server-gate setup -bundled -port 8080
cd /opt/server-gate && sudo docker compose up -d
# open http://<server-ip>:8080
```

This writes `GATE_BIND=0.0.0.0` and `GATE_PORT=8080` into `.env`. Any port works except 80 and 443, which nginx uses. If the port doesn't answer, allow it in your cloud provider's firewall or security group.

To do the same on a gate that's already installed, edit `/opt/server-gate/.env`, set `GATE_BIND=0.0.0.0` and `GATE_PORT=<n>`, then run `sudo docker compose up -d`. Running `setup -port` again doesn't change an existing `.env`.

**The page is then open to the whole internet over plain HTTP, and anyone who signs in is root on the server.** Your password crosses the network unencrypted. As soon as you're in, add your IP under **Settings → Who can open the gate**, and give the gate an HTTPS domain (see "Give the gate its own address"). After that, set `GATE_BIND=127.0.0.1` again so the plain-HTTP port is closed.

**Update:** `cd /opt/server-gate && sudo docker compose pull && sudo docker compose up -d`. To stay on one version, set `GATE_IMAGE` in `.env` to a `:sha-<commit>` or `:<version>` tag.

### Build on the server instead (no registry)

To skip GHCR and GitHub Actions, build the image on the server itself:

```bash
git clone https://github.com/MagdyElsayyad/server-manager-tool.git ~/server-gate-src
cd ~/server-gate-src
sudo docker build --build-arg VERSION=$(git rev-parse --short HEAD) -t server-gate:local .

sudo mkdir -p /opt/server-gate
sudo docker run --rm -it \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v /opt/server-gate:/out \
  server-gate:local setup -bundled -image server-gate:local
cd /opt/server-gate && sudo docker compose up -d
```

`setup -image` writes `GATE_IMAGE=server-gate:local` into `.env`, so compose uses the local image and only pulls `nginx`.

**Update:** pull the source and rebuild, then recreate the gate. Don't run `docker compose pull`, because `server-gate:local` exists in no registry.

```bash
cd ~/server-gate-src && git pull
sudo docker build --build-arg VERSION=$(git rev-parse --short HEAD) -t server-gate:local .
cd /opt/server-gate && sudo docker compose up -d
```

### Push an image to GHCR by hand (no GitHub Actions)

Build on your own computer and push to `ghcr.io/magdyelsayyad/server-gate`. Servers then install and update with the normal commands above.

**1. Create a token.** GHCR accepts only classic personal access tokens:

1. On GitHub, open **Settings → Developer settings → Personal access tokens → Tokens (classic)** (or go to https://github.com/settings/tokens).
2. Click **Generate new token → Generate new token (classic)**.
3. Give it a name (for example `ghcr-push`) and an expiration date.
4. Tick **`write:packages`**. GitHub ticks `read:packages` with it. Leave everything else unticked.
5. Click **Generate token** and copy it right away, because GitHub shows it only once.

**2. Sign in, build and push:**

```bash
echo '<your-token>' | docker login ghcr.io -u magdyelsayyad --password-stdin

docker buildx build --platform linux/amd64,linux/arm64 \
  --build-arg VERSION=$(git rev-parse --short HEAD) \
  -t ghcr.io/magdyelsayyad/server-gate:latest \
  -t ghcr.io/magdyelsayyad/server-gate:sha-$(git rev-parse --short HEAD) \
  --push .
```

On Windows PowerShell, `\` doesn't continue a line, so use this instead. It breaks lines with a backtick:

```powershell
'<your-token>' | docker login ghcr.io -u magdyelsayyad --password-stdin

$sha = git rev-parse --short HEAD
docker buildx build --platform linux/amd64,linux/arm64 `
  --build-arg VERSION=$sha `
  -t ghcr.io/magdyelsayyad/server-gate:latest `
  -t ghcr.io/magdyelsayyad/server-gate:sha-$sha `
  --push .
```

If buildx says multi-platform builds aren't supported, create a builder once with `docker buildx create --use`. Keep the token out of the repo and out of `.env` files. Revoke it from the same GitHub page when you no longer need it.

**3. Make the package public.** GitHub makes a package pushed by hand private, so servers can't pull it and `setup` fails with `error from registry: unauthorized`. You only need to do this once:

1. Open https://github.com/magdyelsayyad?tab=packages and click **server-gate**.
2. Click **Package settings** at the bottom of the right sidebar.
3. Under **Danger Zone**, click **Change visibility**, choose **Public**, type the package name to confirm, and click **I understand the consequences, change package visibility**.

Check it from any machine that isn't signed in to GHCR: `docker pull ghcr.io/magdyelsayyad/server-gate:latest` should now work.

To keep the package private instead, sign in on each server before running `setup` or `docker compose pull`. Use a separate classic token with only `read:packages` ticked, not your push token:

```bash
echo '<read-token>' | sudo docker login ghcr.io -u magdyelsayyad --password-stdin
```

## Standalone install

On a fresh server with nothing on ports 80 and 443, the gate runs its own nginx (`gate-nginx`) next to itself. These are the full steps, starting from an empty Ubuntu or Debian server.

**1. Install Docker** (skip this if `docker compose version` already works):

```bash
curl -fsSL https://get.docker.com | sudo sh
```

**2. Open ports 80 and 443** in the firewall and in your cloud provider's security group. With `ufw`:

```bash
sudo ufw allow 80/tcp && sudo ufw allow 443/tcp
```

Until the gate has its own domain, you reach it either through an SSH tunnel (the default) or directly on a port you choose with `-port` in step 4. Only in the second case does that port need to be open in your cloud provider's firewall.

**3. Point DNS at the server:** for each domain you will serve (for example `panel.example.com` and `app.example.com`), add an A record with the server's public IP.

**4. Write the files**, forcing the bundled nginx:

```bash
sudo mkdir -p /opt/server-gate
sudo docker run --rm -it \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v /opt/server-gate:/out \
  ghcr.io/magdyelsayyad/server-gate setup -bundled
```

Type an admin password of at least 12 characters, or press Enter to have one generated. A generated password is printed once and saved in `/opt/server-gate/.env`. If you built the image on the server, end the command with `server-gate:local setup -bundled -image server-gate:local` instead. To open the gate directly in a browser without an SSH tunnel, add `-port 8080` (or any port other than 80 and 443) to the end of the command.

**5. Start the gate and its nginx:**

```bash
cd /opt/server-gate && sudo docker compose up -d
sudo docker compose ps
```

You should see two containers, `server-gate` and `gate-nginx`. After about 30 seconds, `server-gate` shows as `healthy`.

**6. Sign in.** If you used `-port 8080`, open `http://<server-ip>:8080`. Otherwise, open a tunnel from your own computer:

```bash
ssh -L 7070:127.0.0.1:7070 you@your-server
```

and open http://localhost:7070. Sign in with `GATE_ADMIN_USER` and `GATE_ADMIN_PASSWORD` from `.env`. Then follow "Give the gate its own address" below.

If `docker compose up` reports that port 80 or 443 is already allocated, something else is listening there. Find it with `sudo ss -ltnp 'sport = :80'`, stop it (for example `sudo systemctl disable --now nginx`), then run `docker compose up -d` again.

## Give the gate its own address

Once you can sign in (through the SSH tunnel or the direct port):

1. In **Settings → Who can open the gate**, click **Add my IP** and save. The gate refuses a list that would lock you out.
2. In **Domains**, add `panel.example.com` → container `server-gate`, port `7070`, with HTTPS on. Use `7070` even if you chose another port with `-port`: that's the port inside the container. For a second lock at the nginx level, also put your IPs under "Only allow these IPs".
3. Open `https://panel.example.com`.

If `panel.example.com` is on Cloudflare, set its record to **DNS only** (grey cloud). See "Domains behind Cloudflare" below.

## Security

The gate holds the Docker socket, so **anyone who can sign in is effectively root on the server.** It is built around that:

- Sign-in is a username and password, set in `.env` (`GATE_ADMIN_USER`, `GATE_ADMIN_PASSWORD`, at least 12 characters). The gate stores only a bcrypt hash and re-applies `.env` at every start. Use a long random password: with no second factor, the password and the IP allowlist are the only locks. Keep `.env` readable only by root (`setup` creates it with mode 600).
- An IP allowlist (from `GATE_ALLOWED_IPS` plus the list in Settings) is checked before anything else. Only `/healthz` and the ACME challenge path are open to everyone.
- Failed sign-ins are limited to 8 per IP per 15 minutes. Sessions live in memory for 12 hours, so a restart signs everyone out.
- Changes require a custom header and a same-origin check (CSRF). Cookies are `HttpOnly` and `SameSite=Strict`. The UI is served with a strict Content-Security-Policy.
- Domain names, container names, IPs and ports are checked against strict patterns before they reach an nginx file. "Extra nginx directives" is the one free-form field, and `nginx -t` still checks it.
- The port is bound to `127.0.0.1` by default. `setup -port` publishes it to the internet over plain HTTP: use that only to get started, then switch to an HTTPS domain and set `GATE_BIND=127.0.0.1` again.
- The container runs with a read-only filesystem, no Linux capabilities and `no-new-privileges`.

### Locked out?

Forgot the password, or want to change it: edit `GATE_ADMIN_PASSWORD` in `.env` on the server, then run `docker compose up -d`. The new password replaces the old one at start-up.

Allowlist lockout: set `GATE_ALLOWED_IPS=<your ip>` in `.env` and run `docker compose up -d`.

## Settings (`.env`)

| Variable | Default | Meaning |
|---|---|---|
| `GATE_IMAGE` | `ghcr.io/magdyelsayyad/server-gate:latest` | Image to run; pin a tag to stop updates. |
| `COMPOSE_PROFILES` | `bundled` | `bundled` starts the gate's nginx. Leave it as is. |
| `GATE_NGINX_CONTAINER` | `gate-nginx` | The nginx container the gate controls. Leave it as is. |
| `GATE_NGINX_CERT_DIR` | `/etc/nginx/gate-certs` | Where nginx sees the gate's certificates. Leave it as is. |
| `GATE_ADMIN_USER` | `admin` | Admin username. |
| `GATE_ADMIN_PASSWORD` | required | Admin password, at least 12 characters. Wrap it in single quotes if it contains `$` or spaces. |
| `GATE_ALLOWED_IPS` | empty | IPs or CIDRs allowed to open the gate, comma separated. |
| `GATE_ACME_EMAIL` | empty | Contact for Let's Encrypt (optional). |
| `GATE_ACME_DIRECTORY` | Let's Encrypt production | Set to the staging URL to test. |
| `GATE_SAMPLE_INTERVAL` | `15s` | Host sampling rate (containers: twice this). |
| `GATE_BIND` / `GATE_PORT` | `127.0.0.1` / `7070` | Where the gate's own port is published. `setup -port <n>` sets `0.0.0.0` / `<n>`, which opens it at `http://<server-ip>:<n>`. |
| `GATE_HTTP_PORT` / `GATE_HTTPS_PORT` | `80` / `443` | Host ports of the bundled nginx. Keep 80 and 443; see "Changing the nginx ports" below. |
| `GATE_TRUSTED_PROXIES` | private ranges | Proxies whose `X-Forwarded-For` is believed. |

### Changing the nginx ports

`GATE_HTTP_PORT` and `GATE_HTTPS_PORT` only change the **host** ports that the bundled nginx publishes. Inside the container, nginx still listens on 80 and 443. With `GATE_HTTP_PORT=8081`, plain HTTP reaches your sites at `http://app.example.com:8081` and no longer on port 80. Three things then break:

1. **Let's Encrypt certificates stop working.** Let's Encrypt always checks a domain on port 80, and you can't change that. The gate's own pre-check also calls `http://<domain>/` on port 80. New certificates fail with a "domain doesn't reach the gate" message, and existing ones can't renew, so they expire within 90 days.
2. **HTTP-to-HTTPS redirects lose the port.** The vhosts redirect to `https://<domain>/` with no port number. That works only while `GATE_HTTPS_PORT` stays 443. If you change it, visitors are sent to port 443, where nothing answers.
3. **Visitors must type the port**, because browsers only go to 80 and 443 by themselves.

Also, don't give it the same number as `GATE_PORT` (for example both 8080), or `docker compose up` fails with "port is already allocated".

Change these ports only when something else in front of the server handles ports 80 and 443 and forwards traffic to the new port. Examples are another reverse proxy, a load balancer, or Cloudflare with its own certificates. In that case, turn HTTPS off on the gate's domains, because the front proxy handles certificates.

If you only wanted to free port 80 from another service, stop that service instead and keep 80 and 443 (see "port already allocated" under "Standalone install"). After editing either port, run `sudo docker compose up -d` in `/opt/server-gate`.

## Domain targets

| Target | nginx sends traffic to | Use for |
|---|---|---|
| Container | `http://<container-name>:<port>` on a shared Docker network | Apps in Docker (the usual case). Use the port the app listens on *inside* the container. |
| Host port | `http://<docker-gateway>:<port>` | An app running on the server outside Docker. It must listen on `0.0.0.0`, not `127.0.0.1`. |
| Address | `http://<ip-or-host>:<port>` | Anything else nginx can reach, such as another machine on a private network. |

## Domains behind Cloudflare

Domains whose Cloudflare record is **DNS only** (grey cloud) need nothing extra. Domains that are **Proxied** (orange cloud) need these settings in the Cloudflare dashboard for each site:

1. **SSL/TLS → Overview: choose Full (strict).** Don't use Flexible. With Flexible, Cloudflare talks to your server over HTTP, the gate's nginx redirects it to HTTPS, and browsers loop with `ERR_TOO_MANY_REDIRECTS`. Full (strict) connects over HTTPS and checks the Let's Encrypt certificate the gate issued.
2. **SSL/TLS → Edge Certificates: turn Always Use HTTPS off.** When it's on, Cloudflare redirects every `http://` request, including the check the gate makes before asking Let's Encrypt for a certificate. That check doesn't follow redirects, so it fails with "does not point at this server yet (HTTP 301)". Keep **Force HTTPS** on in the gate's domain form instead: nginx then does the same redirect and still lets Let's Encrypt through.
3. **Don't block Let's Encrypt.** Keep Under Attack mode off for these domains. If a WAF or Bot Fight rule challenges visitors, add an exception for the path `/.well-known/acme-challenge/`, or certificates can't be issued or renewed.
4. **Leave "Only allow these IPs" empty on proxied domains.** Behind the orange cloud, every visit reaches nginx from a Cloudflare address, so an allowlist there blocks everyone, you included. If you need IP limits, use Cloudflare's WAF or Access rules.
5. **Keep the gate's own domain (for example `panel.example.com`) on DNS only.** If it's proxied, **Add my IP** in Settings saves a Cloudflare IP instead of yours, and the gate's allowlist stops protecting anything.

| | Proxied (orange cloud) | DNS only (grey cloud) |
|---|---|---|
| SSL/TLS mode | Full (strict) | Not used |
| Always Use HTTPS | Off | Not used |
| "Only allow these IPs" in the gate | Leave empty | Works |
| Good for the gate's own domain | No | Yes |

## Develop

```bash
# Build and vet without a local Go install
docker run --rm -v "$PWD:/src" -w /src golang:1.26-alpine sh -c 'go vet ./... && go build ./cmd/gate'

# Try a local build the way a server installs it
docker build -t server-gate:dev .
mkdir -p /tmp/sg && docker run --rm -it -v /var/run/docker.sock:/var/run/docker.sock -v /tmp/sg:/out \
  server-gate:dev setup -image server-gate:dev
cd /tmp/sg && docker compose up -d --pull never
```

Publishing: `.github/workflows/image.yml` builds amd64 and arm64 images and pushes them to GHCR on every push to `master` (`:latest`, `:sha-<commit>`; changes to Markdown files alone are skipped), and on tags like `v1.2.3` (`:1.2.3`).

Layout:

- `cmd/gate`: entry point and `setup`
- `deploy`: the compose file, nginx.conf and .env template that `setup` writes (embedded in the binary)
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
