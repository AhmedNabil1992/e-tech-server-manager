# E-Tech Server Manager — native Linux / SoftEther pilot

This fork is adapted for E-Tech Valley's non-Docker Linux servers from MG Server Gate
(`d92a52bb28c21b256194380d6e88f6ba50187a8c`). The upstream MIT license and
copyright are retained. This is a staging release candidate, not a production
certification. It has not been deployed to any customer server.

## Architecture

- **Dedicated core VPS**: one Go binary and a local state directory. No Docker,
  database server, nginx, or public dashboard port required.
- **Managed Linux hosts**: one native agent each, running under a non-root systemd
  account without Docker socket, sudo, customer credentials, or arbitrary remote shell.
- **SoftEther**: the core initiates TCP connections from its configured private VPN
  address to each agent's private IPv4 address (default port 7443). The agent binds
  that exact address, checks the source IP, and pins the core certificate using
  mutual TLS. The core pins the paired agent certificate. Do not expose 7443 on
  the public Internet. VPN network isolation is not a substitute for authentication.
- **Browser**: initial access is over an SSH tunnel to the core's loopback-only
  HTTP listener. A private HTTPS reverse proxy may be designed later; do not open
  the dashboard publicly as a shortcut.

The native API exposes host telemetry, configured systemd checks, local disk
usage, database status counters, alerts, and settings backups. It positively
allowlists routes at both the core proxy and agent. It does not expose Docker,
host logs or command lines, shell execution, deploys, service start/stop/restart,
nginx editing, or remote SQL. Legacy upstream Docker code remains for compatibility
but is not the native installation path.

## 1. Build the exact reviewed version

Use a fresh Linux (Ubuntu 22.04/24.04 systemd host or VM) build environment.
Install a checksum-verified Go 1.27.5 toolchain. Clone this fork from GitHub,
review the source and commit, and build as an **unprivileged** user:

```bash
git clone -b master https://github.com/AhmedNabil1992/e-tech-server-manager.git
cd e-tech-server-manager
git rev-parse HEAD
./scripts/build-native.sh
```

The build script refuses an uncommitted working tree. It creates static Go
binaries (core, agent, optional backup worker) and a SHA256SUMS file in `dist/`. Transfer the approved matching
binaries, checksum file, install script and systemd units securely to the
appropriate hosts. Verify the expected commit/digests separately before running
the installer; a checksum file alone is not proof of provenance. If building for
another architecture, set GOOS=linux and the matching GOARCH.
The installer never fetches or runs an upstream image or Internet install script.

## 2. Set up the dedicated core VPS

Connect it to SoftEther and reserve a stable private IPv4 address. The examples
below use fictitious addresses; substitute your actual VPN addresses.

```bash
ip -o -4 addr show
sudo ./scripts/install-native.sh core --vpn-ip 192.168.30.10
```

Enter a randomly generated admin password at the interactive prompt. The script
creates `etech-gate`, a root-owned environment file at
`/etc/etech-gate/config.env`, and a hardened systemd unit. It does **not** start
the service or change firewall rules. It refuses an existing installation.
Review the configuration, then:

```bash
sudo systemctl enable --now etech-gate
sudo systemctl status etech-gate
sudo journalctl -u etech-gate -n 50 --no-pager
```

The panel listens only on 127.0.0.1:7070. From your trusted workstation connected
to SoftEther:

```bash
ssh -L 7070:127.0.0.1:7070 YOUR_SSH_USER@192.168.30.10
```

Open http://localhost:7070 using the tunnel. Sign in and enable the existing
two-factor authentication immediately; keep recovery codes offline. The native
profile remains a single trusted administrator panel (RBAC and mandatory 2FA
enforcement are not yet implemented).

## 3. Add a managed Linux test host

Connect a disposable host to SoftEther first. Check routing and firewall:
from the core, `ip route get 192.168.30.20` should select the configured VPN
source IP. Allow the agent port only from the core's VPN address at the host
firewall and SoftEther ACL. Leave customer HTTP/HTTPS, SSH, and DB ports
unchanged. The installer does not configure SoftEther or firewall rules.

In Servers > Add server, enter a descriptive name, the test host's private IP
and port. Copy the provided command, which will look like:

```bash
sudo ./scripts/install-native.sh agent --allow '192.168.30.10' --bind '192.168.30.20' --port 7443
```

Run it from the reviewed checkout with its verified `dist/` binaries. Paste
the pairing token at the hidden prompt (not in command-line arguments).
Keep the token and configuration private. In `/etc/etech-agent/config.env`,
configure the actual services required on that host. Empty lists are intentional:
the installer does not assume that every host has all applications.

```bash
sudo systemctl list-unit-files --type=service
sudoedit /etc/etech-agent/config.env
```

Examples, choose only units that must be running on this host:

```dotenv
GATE_SERVICES=nginx.service,php8.3-fpm.service,mariadb.service,freeradius.service
GATE_DISKS=/var/lib/mysql,/var/backups
```

Use `mysql.service` instead of `mariadb.service` as appropriate. Laravel queue
workers can be observed if managed by their own systemd unit (e.g.
`eplay-worker.service`); configure the real name. If managed by supervisor,
systemd can check supervisor itself, not each child worker. SoftEther can be
observed by its actual server/client unit name (often `vpnserver.service` or
`vpnclient.service`). These checks validate unit state, not application-level
job completion, VPN tunnel quality or individual PHP requests. Cron/scheduler
job freshness still needs a heartbeat check. Only list locally mounted disk
paths accessible to the agent. Avoid remote/NFS paths where statfs may hang.

Start the agent after configuring its local services and optional DB below:

```bash
sudo systemctl enable --now etech-agent
sudo systemctl status etech-agent
sudo journalctl -u etech-agent -n 50 --no-pager
```

The panel should show Online and Services & DB. Host sampling defaults to 15 s;
native service/DB/disk checks refresh about every 30 s. Agent restarts use the
existing persistent TLS identity and data directory; the token never needs
to be printed in the terminal. If rotating a token, change the root-only
environment file and restart the agent.

## 4. Optional MySQL / MariaDB monitoring

A systemd service being active does not prove the database answers queries.
The optional local probe uses the installed `/usr/bin/mariadb` or
`/usr/bin/mysql` client, a dedicated localhost account, Unix socket,
five-second timeout, and fixed SHOW GLOBAL STATUS / SHOW GLOBAL VARIABLES
queries. It neither connects over TCP nor reads application tables, nor executes
queries entered in the panel. Nothing requires the DB root password.

On the **database host**, create a distinct local monitoring account with
your normal database administration process (example placeholder — replace
with a unique secret). Start with USAGE only; no schema or elevated privileges:

```sql
CREATE USER 'etech_monitor'@'localhost' IDENTIFIED BY 'REPLACE_WITH_UNIQUE_RANDOM_PASSWORD';
SHOW GRANTS FOR 'etech_monitor'@'localhost';
```

Do not grant SELECT on customer schemas, PROCESS, SUPER, FILE, replication or
write privileges. MySQL documents that SHOW STATUS and SHOW VARIABLES need no
extra privilege; verify the two queries on your installed MariaDB/MySQL version.
Where supported, local socket authentication using a dedicated OS account is
another option. Do not enable remote DB access. References:
[MySQL SHOW STATUS](https://dev.mysql.com/doc/refman/8.0/en/show-status.html),
[MySQL SHOW VARIABLES](https://dev.mysql.com/doc/refman/8.0/en/show-variables.html),
[MariaDB SHOW STATUS](https://mariadb.com/docs/server/reference/sql-statements/administrative-sql-statements/show/show-status).

Create a local client option file owned by root and group `etech-agent`,
mode 0640, inside the root-owned agent config directory. No password is passed
in argv or committed to Git. Use `sudoedit`, then verify permissions:

```bash
sudo install -m 0640 -o root -g etech-agent /dev/null /etc/etech-agent/mysql-monitor.cnf
sudoedit /etc/etech-agent/mysql-monitor.cnf
```

```ini
[client]
user=etech_monitor
password=REPLACE_WITH_UNIQUE_RANDOM_PASSWORD
```

Add to `/etc/etech-agent/config.env`:

```dotenv
GATE_MYSQL_DEFAULTS_FILE=/etc/etech-agent/mysql-monitor.cnf
GATE_MYSQL_SOCKET=/run/mysqld/mysqld.sock
```

Adjust the actual server socket path. An unavailable client, wrong socket/account,
timeout, or missing status fields appears as unavailable/unknown rather than fake
zeros. The panel shows version, connected/running threads, maximum connections,
queries, slow queries, aborted connections, uptime, and traffic totals. Query and
slow-query counters are cumulative since server startup, not per-second values.
A failed check or 90% connection saturation produces an alert. For extra disk
paths the existing core disk percentage threshold is used.

## 5. Pilot acceptance and rollback

- Verify **external** access to the private agent port is blocked; check actual
  VPN source and routing. Verify SSH access only over trusted network(s).
- Check correct server name, CPU/RAM, root disk, traffic, and alerts through the core.
  On the disposable host only, stop a test service and confirm alert plus recovery;
  simulate database login failure using a disposable monitoring account.
- Verify website availability from the manual Uptime page (HTTPS/HTTP checks),
  and compare monitored status with actual systemctl and database client results.
- Check each agent's non-root UID, no sudo or Docker group, state file permissions,
  systemd restrictions, resource use, and logs. Agent does not run arbitrary
  commands or return database error output. Verify actual MySQL/MariaDB and TLS
  connectivity. Exercise VPN disconnect/reconnect and reboot.
- Test encryption/restoration of core settings backup on a disposable core.
  The exported settings do **not** back up database contents, application files,
  agent local configuration or historical metrics. Back those up separately;
  monitor the success of database backup jobs, not only disk usage. See [native encrypted MySQL/MariaDB backups](BACKUPS.md) for the optional independent worker and safe restore-test procedure.
- For updates, manually build and verify reviewed revision, retain previous binary
  and backup state/config, stop only `etech-gate` or `etech-agent` using systemctl,
  replace its binary, and start it again. Roll back the binary if a check fails.
  Manual upgrades only; the web panel cannot install updates.
- This fork is currently public on GitHub. Never commit real secrets, VPN addresses,
  service names from customer installations or customer data. Keep configuration
  and backups on the relevant host.

## Scope and remaining gates

| Area | Native status |
|---|---|
| Native setup, no Docker daemon/socket | Implemented |
| VPN bind, source pin and mTLS | Implemented; actual SoftEther routing/ACL test pending |
| Non-root systemd services | Install scripts and units implemented; test on normal Linux host |
| Linux services, disk paths, local DB status | Implemented; configure actual names and test real versions |
| Browser UI | Native nav, per-server state, DB counters and alert display |
| Alert channels | Core relays incidents; configure/test the chosen existing channel yourself |
| Native MySQL/MariaDB backups | Optional independent encrypted Restic worker; see [BACKUPS.md](BACKUPS.md); live backup and test restore not yet verified |
| Laravel scheduler heartbeat, Supervisor per-process status | Not implemented; separate monitoring work |
| Service control, arbitrary SQL, deployments, nginx edits | Deliberately unavailable in this version |
| Role-based users / enforce 2FA | Follow-up security work |
| Load testing, full OS/package security audit, incident recovery | Pending |

Do not deploy onto critical hosts until the acceptance checks pass.

### Current verification

Using the official checksum-verified Go 1.27.5 toolchain, module verification,
Go Vet, native core and agent builds and targeted native/monitor-only/VPN tests
passed. These tests cover configuration validation, allowlisted routes,
fixed-command database probes with mocked output, disk thresholds, and
alert conditions. Govulncheck v1.11.0 reported no vulnerabilities found for
the Go module; this is not an OS security scan. JavaScript and shell syntax
checks passed. The full upstream test suite was not verified during this
revision; the environment restricted an external-notification-related test
operation. CI is configured to run tests in an isolated network namespace with
loopback only, not to deliver real alerts. The real DB client, systemd/SoftEther
environment, browser rendering and actual production load remain acceptance tests.
