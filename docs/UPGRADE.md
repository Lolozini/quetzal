# Upgrading Quetzal

Quetzal keeps the database as its source of truth, so upgrades are normally a
matter of rolling its Deployment to a newer image. Schema migrations run
automatically on startup.

## Before you upgrade

1. **Check the [CHANGELOG](../CHANGELOG.md)** for the target version (breaking
   changes, new required settings).
2. **Back up the panel database** — it is the source of truth, and the backups
   of the panel hold the game servers' data, not the panel's own. With the
   chart's `databaseBackup.enabled`, take a copy now, whichever the database, and
   wait for it ([where it goes, and how to restore it](INSTALL.md#backing-up-the-panels-database)):

   ```sh
   job="db-before-upgrade-$(date +%s)"   # a name of its own: the last one's Job may still be there
   kubectl -n quetzal create job --from=cronjob/quetzal-db-backup "$job"
   kubectl -n quetzal wait --for=condition=Complete --timeout=10m "job/$job"
   ```

   Without it, for PostgreSQL, take a normal dump. For SQLite, snapshot the volume
   if your storage can (a `VolumeSnapshot`), or copy it out with the panel
   stopped — the database runs in WAL mode, so a copy of a live file can miss
   what the log still holds, and the panel's image has no shell or `tar` for
   `kubectl cp`. The claim is `<release>-data`, `quetzal-data` for a release
   named `quetzal`:

   ```sh
   kubectl -n quetzal scale deploy/quetzal --replicas=0
   kubectl -n quetzal run db-copy --image=busybox:1.37 --restart=Never --overrides='{
     "spec": {
       "securityContext": {"runAsNonRoot": true, "runAsUser": 65532, "seccompProfile": {"type": "RuntimeDefault"}},
       "containers": [{
         "name": "db-copy", "image": "busybox:1.37", "command": ["sleep", "600"],
         "securityContext": {"allowPrivilegeEscalation": false, "capabilities": {"drop": ["ALL"]}},
         "volumeMounts": [{"name": "data", "mountPath": "/data", "readOnly": true}]
       }],
       "volumes": [{"name": "data", "persistentVolumeClaim": {"claimName": "quetzal-data"}}]
     }
   }'
   kubectl -n quetzal wait --for=condition=Ready pod/db-copy
   kubectl -n quetzal exec db-copy -- tar -C /data -cf - . > quetzal-db-$(date +%F).tar
   kubectl -n quetzal delete pod db-copy
   kubectl -n quetzal scale deploy/quetzal --replicas=1
   ```

   The pod is admitted under the Pod Security Standards' `restricted` level,
   as the panel's own is.
3. Note your current version: `curl https://<panel>/api/version` (or the panel
   footer).

## Security hardening in 0.15.0

- Upgrade the API and controller together. Let active backups and transfers
  finish first; disable scheduled chains before the upgrade. New operations
  persist their execution metadata and cancellation generation.
- The data-manager now always installs the root-confined file helper from
  `QUETZAL_IMAGE`. Helm already supplies it. Development controllers must set
  it to an image built from the same checkout and available to the cluster.
  Existing data-manager pods roll once; game pods need not restart for this.
- Stop and start servers using the transparent UDP proxy to activate its new
  flow limit immediately. By design, an already running proxy otherwise keeps
  its helper image until the server next sleeps or another change restarts it.
- Replace remote kubeconfigs that use local credential paths or authentication
  plugins with self-contained service-account configs. A rejected stored config
  cannot be used until it is replaced.
- Channels with their own SMTP host may only contact public addresses. To use
  an internal relay, configure the administrator's panel-wide SMTP settings and
  let channels use that relay without overriding its transport settings.
- If `qctl create` (the command-line client built from `cmd/qctl`, not part of the
  image) previously set variables marked secret by their template,
  **rotate those credentials**: their old values may have reached API readers,
  database copies and exports. Startup now moves values marked secret by the
  current template or the server's pinned revision into encrypted storage under
  the existing key. Already sealed values and unknown public overrides are
  preserved. Credentials whose secret metadata was removed cannot be identified
  automatically; inventory those separately. Previously disclosed copies still
  require credential rotation. Prefer the
  panel/API over `--env` for new secrets, since command-line arguments remain
  visible in process listings and shell history.
- SQLite writers now require owner-only files. API and controller must run as
  the same OS user; retain the encryption key and protect database backups.
- Do not manually delete Jobs for active backups, restores or SQL imports.
  Their completion is durable evidence. If an already observed Job disappears,
  the panel keeps the operation exclusive rather than repeating destructive
  work. An operator must inspect the recorded execution cluster, stop any
  remaining writer pods and establish the real outcome before repairing the
  operation record. Existing orphaned snapshots or previously lost backup
  history are not automatically reconstructed.

## Coming from 0.21.5

This release bounds what an account, a server or a request may take, and gives
what decides for every tenant to superadmins alone. An install with one
administrator and no script has little to do.

**Before**: nothing stops the upgrade. If you delegated admin roles, or run
scripts with an API key, read the two parts about them. Take the database backup
of [Before you upgrade](#before-you-upgrade).

**During**: the data manager of every server is replaced, which ends the SFTP
sessions and the file operations under way. Each managed database restarts once, for a few
seconds. Games are not restarted. A server's
wake-on-connect proxy that is running keeps its old code until the server next
sleeps or is restarted.

**After**:

- Look at the first backup of your largest servers: backup Jobs now have
  [limits](#backups-after-0215).
- Restart a server that keeps its connections to a managed database open, such as
  TeamSpeak ([Databases](#databases-after-0215)).
- Restart your games when it suits you: the limit on what they write outside their
  volume applies from their next start.
- On a remote cluster, apply the manifest of the Clusters page again to get the new
  admission rule. The panel works without it.

### Delegated admin roles after 0.21.5

These actions now take a superadmin, and answer 403 to a scoped admin who could
do them before:

- `settings`: setting the backup target the first time, or changing its address,
  its keys or the repository password (the runner image already took one). How
  many backups are kept stays with the permission; a script that sends `PUT /api/backup-config`
  sends the rest as it is stored, and the secrets empty.
- `clusters`: registering a cluster, or replacing the kubeconfig of one.
- `database-hosts`: giving a managed host an image other than the panel's
  default, when it is created or later; changing the address (`host`, `port`,
  `connectHost`, `connectPort`) of any host that holds databases. The update
  replaces `connectHost` and `connectPort` even when it leaves them out, so a
  script sends them as they are stored.

Nothing set earlier is undone. If you delegated one of these permissions, check
what its holders set: the clusters (the audit log's `cluster.create` and
`cluster.update` say who), the backup target (a server's Backups tab), and the
`image` and addresses of each database host (`GET /api/database-hosts`).

`GET /api/events` takes `audit` besides `notifications`: give the role `audit` if a
script reads it. Channels work as before.

### Accounts and API keys after 0.21.5

- **An API key no longer changes who administers the panel, nor its mail.** A
  superadmin's key gets 403 (`session_required_admin`) for the email settings, the
  security settings, creating, changing or deleting an admin role, and deleting an
  account that has administrator standing. A script that did takes a signed-in
  session. Ordinary accounts are managed by key as before.
- **The mail server's password is to be typed again** when its host, port, TLS
  mode or username changes.
- **Giving an account its first administrator standing signs it out** and deletes
  its API keys, its SSH keys, and its address if nobody confirmed it. Tell its
  owner, who sets the address again from the account page.
- **An administrator's password reset deletes the account's API keys and SSH
  keys**, as a reset by mail already did.
- `POST /api/me/password` takes `code` when the account has two-factor on.
- With a proxy in front of the Ingress that adds to `X-Forwarded-For`, set
  `trustedHops=2` in the chart.

### New limits after 0.21.5

[Limits](LIMITS.md) lists them all. What is already over one stays and works;
what changes for it:

- A server whose variables are over 32 KiB for one, or 128 KiB together, runs as
  before; an edit of its variables, or a change of template, is refused until they
  fit.
- An account with more than 50 SSH keys, or 50 API keys, keeps them and adds no
  other until it has fewer.
- A server with more than 20 notification channels, or a panel with more than 100
  global ones, keeps them.
- An amount of memory, CPU or storage over `1Pi` counts as `1Pi`.
- A game, and an install, writes 10Gi at most outside its server's volume, from its
  next start on. If a game of yours keeps more than that in `/tmp`, raise the
  chart's `scratchLimit` with the upgrade.

### Limits on schedules and templates

Releases after 0.21.5 bound what a schedule and a template hold, well above
normal use. What was saved before stays, with this difference:

- A schedule over the limits (a name of 190 characters, a cron expression of
  256, a command of 4096) keeps running, and can be disabled. Any other change
  asks for it to be shortened first.
- A regular expression over the limits (2048 bytes, 5000 steps once its
  repetitions are written out) in a variable's rules is no longer checked, as
  one that only PHP reads; in a done line, it is no longer looked for, and the
  server's status says so when no other done line is left. A value longer than
  32 KiB is refused by a rule that has a regular expression.
- A variable that an egg writes between quotes in a file patched with the `file`
  parser loses the quotes of that kind in its value, at the server's next start.

### Databases after 0.21.5

- Each managed database restarts once, for a few seconds, on the controller's
  first pass: restart a game server that keeps its connections open (TeamSpeak)
  once the database is back.
- The account of a database has at most 50 connections open at a time; one more
  is refused with `max_user_connections`. Plugins usually keep 10 each: if a
  server has many on one database, give some a database of their own. On an
  external host, an account made before the upgrade gets the limit when its
  password is rotated.
- A server has at most 10 databases. One that has more keeps them, and cannot
  have another until it has fewer than 10.
- An external host at a private or in-cluster address that a `database-hosts`
  administrator set is no longer reached by the panel either: it reads
  unreachable until a superadmin approves the address (**Admin → Database
  hosts**). Until then databases can be neither created, changed nor dropped
  there. Hosts registered before 0.21.5 were approved by that upgrade.
- Changing a database's password closes its connections: the server has to be
  given the new password before it can reach the database again. On an external
  host this takes an administrator account that sees every connection and may
  close them (`PROCESS` and `CONNECTION ADMIN`); without it the password
  changes and the panel says that connections may remain. A MySQL host also
  drops the logins under way at that moment, whoever they are from: the client
  tries again.
- A managed host refuses a query whose temporary files pass 512 MiB, or 1.5 GiB
  for all of them together. Neither counts the tables made with `CREATE
  TEMPORARY TABLE`, and MariaDB before 11.5 has no such limits: past 2 GiB in
  all, the node replaces the pod, and the database is away for a few seconds.
  An InnoDB temporary table, the kind made unless another is asked for, is kept
  in the data volume instead, in a file that shrinks only when the database
  restarts: it counts as the databases do (see [INSTALL.md](INSTALL.md)).
- If a remote cluster's kubeconfig names an address that redirects, put the API
  server's own address in it.

### Backups after 0.21.5

- The Jobs that back up, restore and import have
  [limits](INSTALL.md#backup-target-s3): 4 GiB of memory for `restic`, 2 GiB for
  a step on a database, 50 GiB for the dumps of a server's databases together.
  They had none. A server past one of them is no longer backed up, and the
  backup's message says why: look at the first backups after the upgrade if you
  have databases of tens of gigabytes or volumes of many millions of files.
- A backup, a restore and an import reach the databases of an external host
  under the host's TLS setting, where they checked no certificate. For a host
  set to verify, the default, the certificate has to name the **connect
  address** too, when it is not the administration one; otherwise the backups of
  the servers with a database there fail with a TLS error. Take a backup of one
  after the upgrade.

### Servers and scripts after 0.21.5

- A game or a plugin that called something on a node's **public** address --
  another server's node port, a web server on the same machine -- no longer gets
  there on a network plugin that let it through. Link the servers (*Reachable
  servers*), or list the address in `egressAllow`.
- A subuser with `settings` and not `files` can no longer add options through a
  variable of the startup command. Whoever may need to is given `files`.
- A template imported long ago keeps its default password, Valheim's included:
  change it in the template, and on the servers made from it.
- A server's notification channel stops when the account that chose where it sends
  loses the server's settings; the panel says so. Channels made before the upgrade
  go on until their settings next change.
- A client that read the text of a 500, or the address in `cluster_unavailable` and
  `pod_unreadable`, finds it in the panel's log.
- `HEAD` on a file's content or archive answers 405, and a file operation 409
  (`file_access_changed`) when its account loses the files while it runs.
- A script that starts a suspended server through the API gets a 409, as it did,
  and so does one whose request the suspension overtakes. `qctl set-state` still
  lifts a suspension.

## Upgrade with Helm

```sh
helm upgrade quetzal oci://ghcr.io/lolozini/charts/quetzal \
  --version X.Y.Z \
  --namespace quetzal \
  --reset-then-reuse-values
```

The registry has the chart from 0.5.0 on; for an earlier version, use the file
attached to its release,
`https://github.com/lolozini/quetzal/releases/download/vX.Y.Z/quetzal-X.Y.Z.tgz`,
in place of the `oci://` address. The released chart already points at its own
image. From a checkout of the
repository instead, pin the image yourself:

```sh
helm upgrade quetzal ./deploy/quetzal \
  --namespace quetzal \
  --reset-then-reuse-values \
  --set image.tag=vX.Y.Z
```

- `--reset-then-reuse-values` (Helm 3.14 or later) keeps the settings you changed and
  takes the new chart's defaults for everything else. `--reuse-values` keeps the
  previous release's whole set of values, so a setting the new chart adds never reaches
  you, and the upgrade quietly runs without it. Override only what changes.
- Coming from **0.1.0**: its chart defaulted to an image tag that was never
  published, so an install made from it had `image.tag` set by hand, and
  the upgrade keeps that setting. Pass `--set image.tag=vX.Y.Z`, or
  `--set image.tag=` to follow the chart, or the upgrade stays on the old image.
- The generated `QUETZAL_SECRET_KEY` is reused across upgrades (do not rotate it
  unintentionally — existing encrypted values would become unreadable).
- A `migrate`-only init container applies schema migrations before the new
  apiserver and controller containers start, so the two never race on the
  schema.

## Verify

```sh
# One Deployment, named after the release, holding both containers.
kubectl -n quetzal rollout status deploy/quetzal
curl https://<panel>/api/version    # should report the new commit
```

Game servers are reconciled from the database, so they are re-applied to match
the new controller without manual steps. Running game pods are not restarted by
an upgrade unless their desired spec changed; the release notes say when a
version changes it.

A server's pods run small helpers out of the Quetzal image: the config file
renderer, the SFTP server and the wake-on-connect activator. A running game's pod
keeps the helper image it started with, and gets the new one the next time it
restarts for another reason: a stop and start, hibernation, a changed setting.
The activator is the exception: it takes the new image while its server
sleeps, when nobody goes through it but a player waking the server, who at
worst tries again. In wake-and-drop mode it only runs then, so it takes it with
the upgrade; the transparent proxy carries every player while the game is up,
and takes it the next time the server sleeps. The other is the data manager,
the pod behind the file manager and SFTP: it is replaced by the upgrade itself,
which ends the SFTP sessions and file operations under way, and no game.

## Rolling back

```sh
helm rollback quetzal <REVISION> --namespace quetzal
```

A game started since the upgrade restarts once: the older controller renders its
pod in its own way. One that has run since before the upgrade does not.

Roll back only to a version whose schema is compatible with your current
database. Migrations are forward-only; if a release introduced an incompatible
schema change, restore the database backup taken before the upgrade.

The database records its schema's version, so a version older than an
incompatible change refuses to start on it ("the database was migrated by a
newer version of Quetzal") instead of misreading it. 0.21.5 and earlier do not
check.

What a backup or a schedule's last run says is stored twice from 0.23.0 on: the
sentence, and the codes the panel translates. 0.22.0 writes the sentence alone.
Back on the newer version, a row 0.22.0 wrote over shows that sentence, in
English, until it is written again: the codes left beside it are those of
another message, and are not read.

0.23.0 runs on the database as 0.23.1 leaves it. It does not know of the copies
that moved servers may still have on their old cluster, and leaves them there:
0.23.1 deletes them once you are back on it.

**A restored database does not know the servers made since it was taken.** Their
namespaces and volumes stay on the cluster, but the panel no longer lists them.
From 0.21.5 on, the controller collects only the namespaces of servers that this
database deleted: the others are kept, and named to administrators with the
`servers` permission in a banner and by a `namespace.orphaned` event, for you to
delete by hand once you are sure. An earlier version deletes them, volumes
included, an hour after it first sees them: before restoring a database under one,
scale the panel to zero (`kubectl scale deploy/quetzal --replicas=0`) and take a
backup of any server created since. Either way, take that backup if you want to
make the server again in the panel.

**Going back to 0.21.5 or earlier deletes the backups that a schedule keeps on
its own.** Those versions know one retention, the panel's, and count every backup
of a server together: with a schedule that keeps twelve monthly backups and a
panel that keeps seven, the first backup to succeed after the rollback deletes
all but the seven latest, snapshots included. If any schedule has a retention of
its own ("Backups of this schedule to keep"), before rolling back:

1. Raise the panel's retention (a server's **Backups** tab, **Backup target**)
   above the number of backups that any one server has.
2. Let the backups that are waiting or running finish: each applies the retention
   it started with.

Lower it again only once you are back on a version that knows the schedules'
retentions.

## Upgrading across several versions

Each release's changelog entry opens with what behaves differently for someone coming
from the version before it. Skipping releases means reading each of those blocks;
this is the same list in one place, for the releases since 0.15.0. It is a summary:
the changelog entry it points to has the reasons and the exceptions.

| Moving to | What to do or know |
|---|---|
| 0.15.1 | The hibernation idle timeout is saved with Enter or Save, no longer on every keystroke. |
| 0.15.2 | Nothing: the same code as 0.15.1, rebuilt with a newer Go. |
| 0.16.0 | Nothing required. A managed database host's network policy now closes its egress but for DNS, picked up on the controller's first resync, with no restart. Optional: `networkPolicy.enabled` fences in the panel. |
| 0.16.1 | Upgrade the chart and the image together, as `helm upgrade` does; if you pin the image, move it to 0.16.1 first. On a remote cluster registered with the manifest the panel offers, re-apply that manifest. |
| 0.16.2 | An API client that cleared a server's annotations by sending an exposure without them must send `"annotations": {}` instead. |
| 0.17.0 | Each managed database restarts once, for a few seconds: restart a game server that keeps its connections open (TeamSpeak) once the database is back. An object of a server changed by hand is put back within five minutes. Re-apply the manifest on remote clusters. |
| 0.18.0 | A game's image is looked up again at each start, so a tag that moved upstream (`:latest`) can bring a new game version at the next restart. An owner can no longer switch a server to a load balancer (403). On a cluster whose role cannot relabel namespaces, a server stops until its namespace carries a Pod Security level. |
| 0.19.0 | A set `QUETZAL_SECRET_KEY` that is not 32 raw characters, 44 of base64 or 64 of hex stops the apiserver, controller and `qctl`. Session cookies are Secure as soon as `ingress.tls` is true (set `secureCookies=true` when TLS ends at a proxy). A namespace without a server row waits an hour before it is collected: read the restore warning above before restoring a database. The controller restarts if it makes no progress for ten minutes. The activator's proxy refuses connections beyond its limits. |
| 0.20.0 | A script that changed an account's address or password, set up or switched off two-factor, or made or deleted API keys or SFTP keys with an API key gets 403 and must use a session. `PUT /api/me/email` takes `password` (and `code`). A password reset deletes the account's API keys and SFTP keys. The first start with a valid `QUETZAL_SECRET_KEY` seals secrets an instance had written in clear text. |
| 0.22.0 | See [Coming from 0.21.5](#coming-from-0215): superadmins alone decide what gives every tenant's data, accounts and servers are held to [limits](LIMITS.md), and the data manager of every server is replaced, not the games. |
| 0.23.0 | Nothing required. Each time the controller starts, two pods of the Quetzal image live for about a minute in a namespace of their own on every cluster, to find out whether it applies NetworkPolicies (`networkPolicyCheck: false` turns that off). `restic` and MariaDB are pulled by digest: nodes that had these images loaded by tag, without a registry, need them by digest or images of your own. Going back to 0.22.0 needs no restore. |
| 0.23.1 | The chart refuses `persistence.enabled=false` with SQLite: set a volume or PostgreSQL first. Import again an egg whose configuration files set a number, a boolean or a conditional replacement: they were left out. Over SFTP, a plain rename no longer replaces a file. Going back to 0.23.0 needs no restore. |

The per-address limit of 0.19.0 turned players behind a proxy or a NAT away: go to 0.20.0
rather than stopping at 0.19.0 if you run servers in proxy mode.

## Version pinning

Pin a released tag (`vX.Y.Z`) in production rather than `latest`/`main`, so
upgrades are deliberate and reproducible. Releases (image + packaged Helm chart)
are published on the GitHub Releases page.
