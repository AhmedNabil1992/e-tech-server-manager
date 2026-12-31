# Native encrypted MySQL / MariaDB backups (opt-in staging release)

Upstream introduced Docker database backups and disposable restore tests in
[2e007f3 (#40)](https://github.com/MagdyElsayyad/mg-server-manager/commit/2e007f3).
E-Tech uses its useful architecture (Restic encrypted snapshots, command
exit-status-aware dumps, separate recovery testing), **without** importing the
Docker runner, privileged socket, database root password, PostgreSQL, or remote
restores. The new worker is separate from the monitoring agent. The dashboard
never executes a backup/restore or reads the dump, credential files or repository.
This is an opt-in addition, not a backup policy automatically enabled on hosts.

## 1. Prepare a dedicated test DB host and backup disk

Build a reviewed revision with `scripts/build-native.sh` and transfer the
verified binaries and checksums as described in [PRODUCTION.md](PRODUCTION.md).
Install trusted MySQL or MariaDB client/dump tools that match the DB server,
and Restic **0.17 or newer** supporting `backup --stdin-from-command` and JSON
summaries. Check `restic version` and `restic backup --help`. Standard packages
on older Ubuntu may be too old; use a separately verified official release
if necessary. There is no automatic download.

Use a dedicated **mounted local filesystem**, for example `/mnt/etech-backups`.
Do not use the production DB's filesystem or an unmounted fallback path.
Reserve space and schedule the first full backup in a low-traffic window.
Each host/instance needs its own encrypted repository and unique credentials.
Keep a second independent offsite copy and the repository password securely
backed up separately; local-only snapshots do not protect against disk/host
loss or a compromised backup user.

On a fresh test installation, with the native agent already installed:

```bash
sudo groupadd --system etech-backup-status
sudo useradd --system --user-group --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin etech-backup
sudo install -d -o root -g etech-backup -m 0750 /etc/etech-backup
sudo install -d -o etech-backup -g etech-backup-status -m 2750 /var/lib/etech-backup-status
mountpoint /mnt/etech-backups
# Only after confirming the dedicated filesystem really is mounted:
sudo install -d -o etech-backup -g etech-backup -m 0700 /mnt/etech-backups/repo
```

These are one-time commands; review existing users/directories instead of
recreating them or overwriting any existing secret. The backup worker refuses
noncanonical paths, missing mounts, system schema names, invalid database names,
exposed secret files, and concurrent jobs. It never initializes or prunes a
repository automatically.

## 2. Separate DB credentials and repository password

Create a dedicated localhost **backup** DB account, different from the
monitoring account. Scope it to the required application schemas. Backup
credentials necessarily allow reading the data being backed up and must be
protected from the agent, the dashboard and other users. Do not use database
root or re-use application credentials.

For tables/data/views the DBA can begin with database-scoped SELECT and SHOW
VIEW for every listed schema. Decide whether stored routines, triggers and
events are part of your recovery requirements. Including them may require
additional privileges depending on database/version (TRIGGER and EVENT may
permit changes to those objects; routine visibility varies). Grant only the
minimum after reviewing the official server documentation and a test dump.
If excluded, the backup **does not** restore these objects; maintain an
independent verified copy of their definitions. Do not grant broad privileges
merely to make the backup succeed.

References: [MySQL mysqldump](https://dev.mysql.com/doc/refman/8.0/en/mysqldump.html),
[MariaDB mariadb-dump](https://mariadb.com/docs/server/clients-and-utilities/backup-restore-and-import-clients/mariadb-dump).

Create these files once and edit securely with `sudoedit`:

```bash
sudo install -o root -g etech-backup -m 0640 /dev/null /etc/etech-backup/mysql-backup.cnf
sudo install -o root -g etech-backup -m 0640 /dev/null /etc/etech-backup/restic-password
sudo install -o root -g root -m 0600 /dev/null /etc/etech-backup/config.env
sudoedit /etc/etech-backup/mysql-backup.cnf
sudoedit /etc/etech-backup/restic-password
sudoedit /etc/etech-backup/config.env
```

Client file (unique secret; no passwords on command lines or in Git):

```ini
[client]
user=etech_backup
password=REPLACE_WITH_UNIQUE_SECRET
```

Only a local Unix socket is used. Keep the Restic password file private and
populate it with a unique strong repository password (not the DB password).
Example systemd environment file, using example database names only:

```dotenv
GATE_BACKUP_ENGINE=mariadb
GATE_BACKUP_DATABASES=example_app,example_queue
GATE_BACKUP_PROGRAMMABLE=include
GATE_BACKUP_DEFAULTS_FILE=/etc/etech-backup/mysql-backup.cnf
GATE_BACKUP_SOCKET=/run/mysqld/mysqld.sock
GATE_BACKUP_MOUNT=/mnt/etech-backups
GATE_BACKUP_REPO=/mnt/etech-backups/repo
GATE_BACKUP_PASSWORD_FILE=/etc/etech-backup/restic-password
GATE_BACKUP_STATUS_FILE=/var/lib/etech-backup-status/status.json
```

Choose `mysql` or `mariadb` explicitly. Choose `include` or `exclude` for
programmable DB objects explicitly; no silent default. The example chooses
include because application behavior may depend on these objects.

The dump uses a consistent transaction with quick streaming and no ordinary
table locks. This does not guarantee consistency for nontransactional tables
(e.g. MyISAM), or concurrent schema changes. Coordinate DDL and validate
application-level consistency, account grants/definers, cross-schema data and
your recovery point/time objectives with the DBA. System schemas and DB user
grants are intentionally excluded and need separate recovery plans.

Initialize a **new** repo once as the backup account, only after confirming the
mount and password:

```bash
sudo -u etech-backup restic --repo /mnt/etech-backups/repo \
  --password-file /etc/etech-backup/restic-password --no-cache init
```

Do not initialize an already existing repository. Keep the password offline;
losing it may make all backups unrecoverable. Restic encrypts repository
contents; the worker streams the SQL directly to it using
[`--stdin-from-command`](https://restic.readthedocs.io/en/stable/040_backup.html#reading-data-from-a-command)
so a dump failure cannot masquerade as a successful piped dump. A success
status is published only after a successful command and a nonempty snapshot
summary. The worker retains the last good success metadata on a failed run,
not the database dump itself.

## 3. Install and test the local worker

After verifying the transferred dist checksums and reviewed commit:

```bash
sudo install -o root -g root -m 0755 dist/etech-backup /usr/local/lib/etech-server-manager/etech-backup
sudo install -m 0644 deploy/native/etech-backup.service /etc/systemd/system/etech-backup.service
sudo install -m 0644 deploy/native/etech-backup.timer /etc/systemd/system/etech-backup.timer
sudo systemctl edit etech-backup.service
```

Set an exact restrictive mount/path drop-in, adjusting the path to your real
dedicated filesystem:

```ini
[Unit]
RequiresMountsFor=/mnt/etech-backups
ConditionPathIsMountPoint=/mnt/etech-backups

[Service]
ReadWritePaths=/mnt/etech-backups/repo
```

The service user has no sudo, no Docker socket and no network address family
other than Unix sockets; there is no remote backup destination in this initial
implementation. It does not have permission to write the DB state directory.
The first run can take a long time and consume DB I/O; test on a disposable
representative copy first. Do not run on critical production until approved.

```bash
sudo systemctl daemon-reload
sudo systemctl start etech-backup.service
sudo systemctl status etech-backup.service
sudo journalctl -u etech-backup.service -n 50 --no-pager
sudo -u etech-backup restic --repo /mnt/etech-backups/repo \
  --password-file /etc/etech-backup/restic-password --no-cache snapshots --tag etech-native-mysql
```

Only after the staging restore/recovery test succeeds, enable scheduling:

```bash
sudo systemctl enable --now etech-backup.timer
systemctl list-timers etech-backup.timer
```

Default local time 03:00 daily, randomized delay 0-15 minutes; change the timer
to suit the workload. It is persistent across downtime. No auto-prune/forget
is enabled, so plan retention and monitor disk free space; review retention
against RPO/RTO and protection against accidental deletion before enabling it.

## 4. Read-only dashboard integration

Give the agent access to **only** the status group, not the backup user group
or repository/credential directories:

```bash
sudo systemctl edit etech-agent.service
```

```ini
[Service]
SupplementaryGroups=etech-backup-status
```

Add to `/etc/etech-agent/config.env`:

```dotenv
GATE_MYSQL_BACKUP_STATUS_FILE=/var/lib/etech-backup-status/status.json
GATE_MYSQL_BACKUP_MAX_AGE=36h
```

Then reload systemd and restart **only the monitoring agent**. The dashboard
Services & DB card displays the last attempt, last successful backup, dump
size and state. Failed, overdue, missing and invalid status create alerts.
The initial in-progress first backup is explicitly labelled; no successful
backup is assumed. A failed later attempt preserves last-success information.
The JSON read is bounded, rejects symlinks/FIFOs, and excludes snapshot IDs,
DB names, passwords and raw errors from the monitoring API. Raw SQL is never
written to the agent state or sent to core.

## 5. Recovery test — separate disposable VM only

A snapshot summary is **not evidence that recovery works**. Unlike upstream's
Docker-based throwaway restore tests, we intentionally provide no automatic
SQL restore on a managed production host. Create a disposable isolated
MySQL/MariaDB VM of the appropriate version and use a tested copy of the repo.
Do not connect the VM to customer integrations, VPN routes to production DBs,
mail/webhooks or production credentials. Disable its event scheduler before
restoring so recovered events cannot act on production systems.

- Run Restic integrity checking on the test copy (including `check --read-data`
  when time/I/O allow), and list the snapshot IDs with `snapshots`.
- Select a known snapshot and restore its `mysql.sql` into a private temporary
  directory on the disposable VM with `restic restore SNAPSHOT_ID --target PATH`
  (replace both placeholders).
- Confirm the target DB instance is the disposable one, not production. Import
  with that instance's local administrative client and socket; verify schemas,
  tables, row counts, integrity, applicable routines/triggers/events and a
  representative application workflow. Compare expected facts with source/test
  records and measure recovery time. Handle SQL files as sensitive data.
- Record the snapshot ID, date, and results in the recovery runbook. Safely
  destroy the disposable VM and sensitive temporary data according to your
  retention policy.

Repeat tests regularly and after major DB or backup version changes. Use the
existing backup system until this new worker and restores are proven.

## Other upstream changes reviewed

- [#42 reverse connections behind NAT](https://github.com/MagdyElsayyad/mg-server-manager/commit/a6d7c75):
  deferred. SoftEther already gives the native core a private path to agents;
  avoid a second listener and pairing channel until an actual routing need.
- [#41 Cloudflare DNS-01 wildcard certificates](https://github.com/MagdyElsayyad/mg-server-manager/commit/a6a3b1d):
  deferred. Native management does not modify nginx or hold Cloudflare DNS tokens.
  Existing certificate management remains independent.

No production DB has been accessed, and no DB users, cron jobs, timers,
VPN settings, or services have been changed on your infrastructure by this update.

## Verification of this change

The native backup, monitor and configuration tests passed with the race
detector. The opt-in integration test passed with Restic 0.18.1: an encrypted
repository accepted a synthetic SQL fixture, Restic returned the original
bytes, and a failed producer did not create a snapshot. Run it with
`ETECH_BACKUP_RESTIC_TEST=1 go test -run '^TestNativeResticRoundTrip$' -v ./internal/nativebackup`
when Restic is installed. Go vet, binary builds and govulncheck also passed.
This is not a live MySQL/MariaDB or systemd deployment test; test both
backup and a complete isolated recovery with your actual database version,
permissions, datasets, storage and systemd setup before enabling the timer
on production.
