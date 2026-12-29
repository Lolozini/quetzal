# Installing Quetzal

Quetzal runs as one Deployment in your cluster, whose pod holds two
containers — an API server and a controller — backed by a database. The
bundled Helm chart wires up RBAC, the Deployment, a Service, and an optional
Ingress.

## Prerequisites

- A Kubernetes cluster, **1.30 or later**, and `kubectl` access. The chart
  refuses anything older: the admission policy that keeps the control plane's
  account inside its own namespaces is a ValidatingAdmissionPolicy, GA in
  1.30. Quetzal's end-to-end suite runs on **1.37** on every change (the
  version is set in the `Makefile`), and the reference install runs on **1.36**. Nothing else it uses is newer than
  1.23 — there are no native sidecars, no admission webhooks, no custom
  resources.
- **A network plugin (CNI) that applies NetworkPolicies**, ingress and egress:
  Calico, Cilium, kube-router (which K3s embeds) and the like. Everything that
  keeps a game server away from the others, from the cluster's API and from your
  network is a NetworkPolicy, and Kubernetes accepts them whether or not anything
  applies them: with Flannel alone, for one, they do nothing and nothing fails.
  The controller finds out each time it starts and warns, in the panel under
  *Admin → Clusters* and in its log; it does not stop the servers. The chart's
  `networkPolicyCheck: false` turns that off. The check looks at one node, and
  at a pod's way out to the API server: it says nothing of a plugin that
  applies policies on some nodes only, or one way only. When it cannot tell --
  a cluster where no new pod reaches the API server, for one -- it says so in
  the controller's log once and tries again at the next start. A controller
  stopped in the middle leaves the namespace `quetzal-srv--network-check`, two
  finished pods in it, which the next check removes; with the check turned off
  since, delete it yourself.
- [Helm](https://helm.sh/) v3.
- A storage class for persistent volumes. Single-node setups can use a
  local provisioner such as [local-path](https://github.com/rancher/local-path-provisioner).
  A local volume ties each server to the node that holds it: if that node goes
  down, its servers can neither start nor show their files until it is back
  (the panel says so). Networked storage lets them start elsewhere.
  A volume's size is what the panel counts against an account's storage quota
  and the chart's `maxVolumeSize`, but local-path and other directory-backed
  provisioners do not enforce it: a server, its uploads and SFTP can write past
  it until the node's disk is full. If you give servers to people you do not
  trust, use a storage class that enforces the size (block devices, LVM, a
  ZFS or Ceph provisioner), or keep the node's volumes on a filesystem of their
  own so that a full one stops only the servers.
  What a game writes outside its volume, in `/tmp` for one, is on the node's
  disk too, and held to the chart's `scratchLimit` (10Gi) by Kubernetes.
- For per-server CPU/RAM graphs: [metrics-server](https://github.com/kubernetes-sigs/metrics-server)
  (optional; the panel degrades gracefully without it).

## Container images

Images are published to the GitHub Container Registry:

```
ghcr.io/lolozini/quetzal:latest      # rolling build of main
ghcr.io/lolozini/quetzal:vX.Y.Z      # tagged releases (recommended)
```

Pin a released tag in production rather than `latest`.

A game server runs its template's image, which each node pulls with no pull
secret: an image from a private registry is pulled only where the nodes hold
its credentials themselves (in containerd's registry configuration, say). The
panel has no setting for them.

## CPU architectures

The Quetzal image is published for **amd64** and **arm64** (on `latest`, and on
releases after 0.4.0), so the panel runs on ARM clusters too: Raspberry Pi,
Ampere, Graviton. The images Quetzal starts on its own also exist for both:
the helper that serves the file manager, SFTP and wake-on-connect, restic for
backups, the managed MariaDB.

**Not every game does.** A game server runs its own image, and many games are
published for amd64 only:

| Game | amd64 | arm64 |
|---|---|---|
| Minecraft Java, on the Java images Pelican's and Pterodactyl's eggs use | yes | yes |
| Games installed through SteamCMD (Valheim, Rust, Counter-Strike…) | yes | **no** |
| Any other egg | depends on the egg's image | |

Games installed through SteamCMD are amd64 only, because SteamCMD itself is:
Valheim, Satisfactory, Rust, ARK, Counter-Strike and most Steam dedicated
servers. Before running an imported egg on arm64, check the platforms of its
image:

```sh
docker buildx imagetools inspect <image> | grep Platform
```

A server whose image has no arm64 build fails to start on an arm64 node, with
`exec format error` in its log.

**On a cluster with both kinds of nodes**, Quetzal doesn't yet choose the node
from the game's image: an amd64-only server can be scheduled on an arm64 node.
Until it does, keep game servers off the arm64 nodes with a taint, which game
servers don't tolerate:

```sh
kubectl taint nodes <arm64-node> arch=arm64:NoSchedule
```

The panel itself can still run there: give the chart a matching toleration
(`tolerations` in `values.yaml`).

## Install with Helm

Quetzal runs **one instance per cluster**. Every instance names the namespaces
of its servers and database hosts `quetzal-srv-*` and `quetzal-db-*`, and tells
its own apart by that prefix: a second instance on the same cluster could reach
the first one's servers. The chart refuses to install where another release of
it already runs, or on a cluster another panel registered with its setup
manifest (below). That check reads the cluster, so `helm template` and the tools
built on it skip it: keep to one instance there yourself.

The chart is published to the GitHub Container Registry, at the release's
version and pointing at its image, so there is nothing to clone (Helm 3.8 or
later):

```sh
helm install quetzal oci://ghcr.io/lolozini/charts/quetzal \
  --version X.Y.Z \
  --namespace quetzal --create-namespace \
  --set ingress.enabled=true \
  --set ingress.host=quetzal.example.com \
  --set ingress.tls=true \
  --set ingress.tlsSecretName=quetzal-tls
```

The registry has the chart from 0.5.0 on. Each
[release](https://github.com/lolozini/quetzal/releases) also carries it as a
file, which is the way to install 0.4.0 and earlier:

```sh
helm install quetzal \
  https://github.com/lolozini/quetzal/releases/download/vX.Y.Z/quetzal-X.Y.Z.tgz \
  --namespace quetzal --create-namespace \
  --set ingress.enabled=true \
  --set ingress.host=quetzal.example.com \
  --set ingress.tls=true \
  --set ingress.tlsSecretName=quetzal-tls
```

Both are signed; the [security policy](../SECURITY.md#verifying-the-images)
shows how to check them. The chart refuses unknown values (a typo fails the
install instead of being ignored), needs Kubernetes 1.30 or later, and its pod
is admitted under the Pod Security Standards' `restricted` level.

Or from a checkout of the repository, pinning the image yourself:

```sh
helm install quetzal ./deploy/quetzal \
  --namespace quetzal --create-namespace \
  --set image.tag=vX.Y.Z \
  --set ingress.enabled=true \
  --set ingress.host=quetzal.example.com \
  --set ingress.tls=true \
  --set ingress.tlsSecretName=quetzal-tls
```

**Serve the panel over HTTPS.** Passwords, two-factor codes, session cookies
and the console all cross the Ingress, so the commands above publish it with
TLS. `quetzal-tls` is a `kubernetes.io/tls` Secret in the release's namespace
holding a certificate for the host: create it yourself, or let cert-manager
issue it by giving the Ingress a `cert-manager.io/cluster-issuer` annotation
through `ingress.annotations`. With `ingress.tls` on, the session cookies are
marked Secure. When TLS ends at a load balancer or proxy in front of the
cluster instead, leave `ingress.tls` off and set `secureCookies=true`. Without
either, the panel and its sign-ins travel in clear text. With such a proxy, if it
adds to `X-Forwarded-For`, set `trustedHops=2` as well: the sign-in limits would
otherwise count everyone as its address.

See the [chart's README](../deploy/quetzal/README.md) and
[values.yaml](../deploy/quetzal/values.yaml) for every option.
Common ones:

| Setting | Purpose |
| --- | --- |
| `image.tag` | Image version to run (pin a release). |
| `ingress.enabled` / `ingress.host` | Expose the panel over an Ingress. |
| `persistence.*` | PVC for the SQLite database (the source of truth). `persistence.enabled=false` needs `db.driver=postgres`; the chart refuses it with SQLite, whose database would go with the pod. |
| `databaseBackup.*` | A nightly copy of the panel's own database, off by default: see [Backing up the panel's database](#backing-up-the-panels-database). |
| `persistence.existingClaim` | Mount a claim you made yourself instead (a pre-provisioned volume, or an existing install you are moving onto this chart). |
| `secretKey.existingSecret` | Take the encryption key from your own Secret rather than one the chart generates. |
| `db.host`, `db.port`, `db.name`, `db.user` | PostgreSQL field by field: see *Database* below. |
| `db.password` / `db.existingPasswordSecret` | Its password, in a Secret the chart creates or in one of yours. |
| `db.sslMode` / `db.sslRootCertSecret` | TLS to the database, and the CA that checks its certificate. |
| `db.existingSecret` | Or a whole PostgreSQL DSN, from your own Secret rather than from `db.dsn`. |
| `extraEnv` | Extra environment for every container. `TZ` sets the zone shown in logs, the one game servers run in (a running server takes it at its next start), and the one a schedule that names none of its own is read in — each schedule can carry its own IANA zone instead. |
| `nodePort.min` / `nodePort.max` | The node ports servers and their SFTP are published on. On a shared cluster, give Quetzal a block of its own: see *Node ports* below. |
| `retention.eventDays` | How long delivered events are kept (default 30; 0 keeps everything). The event table is written on every power action, crash and restart. |
| `retention.auditDays` | How long audit entries are kept. **0 by default — nothing is deleted**; set a number of days if you would rather bound the table. |
| `replicaCount` | Control-plane replicas. More than one needs `db.driver=postgres` and `persistence.enabled=false`; the chart refuses the other combinations rather than let two pods share one SQLite file. |
| `image.repository` / `image.tag` | Also the image used for the file-manager, config-render, SFTP and wake-on-connect helpers (`QUETZAL_IMAGE`); the chart derives it, there is nothing to set. |

**Node ports.** A server published on a node port — the default for a new
one — and its SFTP take theirs from `nodePort.min`–`nodePort.max`, which is
by default the cluster's whole range, 30000-32767. They are drawn at random; an
administrator can then choose another free one of that range on the server's page
(*Public address, node ports and Service annotations*, `nodePorts` in the API),
to match a firewall rule or an address players already know. A port chosen that
a Service outside Quetzal holds is accepted, then refused by the cluster: the
server is moved as described below. Quetzal knows the ports it
handed out, not the others: an ingress controller's LoadBalancer Service, or
any NodePort Service made outside Quetzal, draws from the same range. When
the cluster refuses a server's Service for a port it already gave away,
Quetzal sets that port aside, moves the server to another one and records a
`server.port-moved` event — and the address its players use changes. To keep
that from happening, give Quetzal a block nothing else draws from, and open
it on the firewall. Kubernetes hands out its own node ports from the top of
the range first, and the first ones last (30000-30085 with the default
range), so a block at the bottom of the range is the quietest place:

```sh
--set nodePort.min=30000 --set nodePort.max=30085
```

**Behind a router.** When players reach the cluster through a port forward —
a home router sending 9987 to node port 30025 — the address the panel works
out is the node port, which nothing outside answers on. An administrator
gives the server its public address in its settings (*Public address, node
ports and Service annotations*): a host, and the port players use for each of its
ports. The panel shows that instead; the cluster is not touched. The same
place edits the Service's annotations, such as an external-dns
`hostname` (external-dns must run with `--source=service` to read it).

**Behind a proxy.** The file manager sends uploads in pieces of at most
16 MiB, each its own request sized to take a few seconds, so a proxy's read
timeout (Traefik 3 gives a request 60 seconds) no longer bounds the size of a
file. The proxy must still accept a request body that large: ingress-nginx
takes 1 MiB by default, so give the Ingress
`nginx.ingress.kubernetes.io/proxy-body-size: 32m` through `ingress.annotations`.
Traefik sets no limit.

### Secret key

Quetzal encrypts application secrets (S3 creds, SMTP, server secret env) at rest
with a key from `QUETZAL_SECRET_KEY`. The chart generates one on first install
and reuses it across upgrades.

To hold the key yourself — in SOPS, or an external secret operator — point the
chart at your own Secret and it will generate nothing:

```sh
--set secretKey.existingSecret=my-quetzal-key \
--set secretKey.existingSecretKey=QUETZAL_SECRET_KEY
```

**Rendering without the cluster generates a new key every time.** The chart reuses
the key by looking up its own Secret, and a renderer that has no cluster to ask (Argo
CD, or Flux or a pipeline that runs `helm template`) finds nothing, so each render
issues a key of its own and the next sync replaces the one your data is encrypted
with. Under any of them, make the key yourself and pass it as
`secretKey.existingSecret`.

Whichever way you manage it, keep the value stable. Everything already encrypted
becomes unreadable under a new key, so an install that holds data wants the old
key migrated across, not a fresh one issued.

**The key is 32 bytes, in one of three forms**: 32 raw characters, 44 characters of
base64, or 64 hexadecimal characters (`openssl rand -hex 32` prints the last,
`openssl rand -base64 32` the second). Anything else stops the apiserver, the
controller and `qctl` (the command-line client, built from `cmd/qctl`; the image does
not ship it) at start, with a message that names the variable and never
shows its value. An instance with no key at all still starts, warns, and writes its
secrets in clear text; the first start that has a valid key seals those secrets
(S3 credentials, SMTP, channel and cluster settings, 2FA secrets, database
passwords, server secret variables) and logs how many.

### Database

- **SQLite** (default): single file on a PVC; simplest for a single-node install.
  Writable database files and existing journals/WAL sidecars are restricted to
  their owner (`0600`). Run API and controller under the same OS account and
  keep the containing directory and database backups private.
- **PostgreSQL**, for multi-replica / production. Give the server field by
  field: nothing to escape, and only the password is secret.

  ```yaml
  db:
    driver: postgres
    host: postgres.databases.svc.cluster.local   # an address, not a URL
    port: 5432          # the default
    name: quetzal       # the default
    user: quetzal       # the default
    existingPasswordSecret: quetzal-db   # a Secret of yours, or db.password
    existingPasswordSecretKey: password  # the default
    sslMode: verify-full                 # libpq's sslmode; empty = prefer
    sslRootCertSecret: postgres-ca       # the CA that signed the server's certificate
  ```

  `db.password` puts the password in a Secret the chart creates;
  `db.existingPasswordSecret` reads it from one you keep yourself — in SOPS,
  from an external secret operator, or the app Secret of a CloudNativePG
  cluster, which holds it under `password`. `db.sslMode` is libpq's: `disable`,
  `allow`, `prefer` (PostgreSQL's default, what an empty value keeps: TLS when
  the server offers it, its certificate unchecked), `require`, `verify-ca` or
  `verify-full`; the CA in `db.sslRootCertSecret` is mounted read-only at
  `/etc/quetzal/db-ca`. Each process names itself to the server
  (`application_name`: `quetzal-apiserver`, `quetzal-controller`,
  `quetzal-migrate`) and gives up connecting after 10 seconds.

  A whole DSN still works instead: `db.dsn=postgres://…`, which the chart
  also keeps in a Secret, or `db.existingSecret` and `db.existingSecretKey`
  for one of yours. The chart refuses both ways at once, and PostgreSQL given
  neither.

  The pods read these settings when they start: restart them after changing
  one. Outside the chart, the same settings are environment variables:
  `QUETZAL_DB_DRIVER`, then `QUETZAL_DB_DSN` or `QUETZAL_DB_HOST`, `_PORT`,
  `_NAME`, `_USER`, `_PASSWORD`, `_SSLMODE` and `_SSLROOTCERT`.

Schema migrations run automatically (a `migrate`-only init container runs before
the app starts, so the API server and the controller never race to migrate
the schema).

## First run

Open the panel and complete the first-run admin setup (create the initial admin
account). It asks for a setup code, so that whoever reaches a freshly published
panel first cannot make themselves its administrator: the panel prints the code
in its log until the account exists.

```sh
kubectl -n quetzal logs deploy/quetzal -c apiserver | grep "setup code"
```

From there you can register clusters, import templates/eggs, and create
servers. Coming from Pterodactyl, see [Migrating from Pterodactyl](MIGRATING.md) to bring your
eggs over and move your servers' files in.

A server is created from a template. A new install starts with four built-in
ones (Minecraft with Paper, Minecraft with a CurseForge modpack, Valheim, and a
generic container), loaded the first time the panel starts, so a first server needs
no import. For any other game, import its egg under Admin → Eggs / templates. An
egg file from [Pelican's repositories](https://github.com/pelican-eggs) can be
imported by its URL; see [Import the eggs](MIGRATING.md#1-import-the-eggs).

The built-in templates are loaded once, into an instance that has none. An install
that already has templates, or whose administrator deletes these, is not given
them again.

## Backup target (S3)

Backups run `restic` against an S3-compatible bucket, configured in the panel: an
administrator opens any server's **Backups** tab and clicks **Backup target**. The
target is the panel's, not that server's. Restic is not an upload-only client: it reads its own
index and lock files on every run, and prunes old data when a snapshot is
forgotten. The key you give Quetzal therefore needs full object access to the
prefix, not just write access:

| Operation | Needed for |
|---|---|
| `s3:ListBucket` (on the bucket, limited to the prefix) | finding the repository and its snapshots |
| `s3:GetObject` | reading the index, config and lock files |
| `s3:PutObject` | writing snapshots |
| `s3:DeleteObject` | retention (`--keep-last`) and deleting a snapshot |

A write-only key — the sane choice for a one-way backup cronjob, and a common
thing to have lying around — fails on the very first run with
`create key in repository … failed: Stat: Access Denied`. If you see that, the
credentials are the thing to check, not the endpoint or the bucket name.

Point Quetzal at its own prefix rather than sharing one with other backups: it
creates a separate repository per server underneath, and retention deletes
inside it.

The bucket has to exist already. Quetzal checks it when you save the target and
refuses one it cannot find, because restic would otherwise create it: a typo in
the name would not fail, it would quietly start a second bucket and send the
backups there.

Deleting a server purges its snapshots along with its volume. Nothing in the
panel could reach them afterwards — no row references them — so leaving them
would mean paying to store data that can no longer be listed or restored. Take a
copy first if you want to keep a deleted server's history.

**A server's databases go into its backups.** Before restic runs, each of the
server's databases is dumped (`mariadb-dump --single-transaction`, with its
routines, triggers and events) into the snapshot, next to the files; a restore
can load them back, each emptied first. The dump and the load run in the
backup Job, in the server's namespace, with the server's own database account,
and use the MariaDB client tools of an image: the one an administrator gave a
managed host, and `mariadb:12.3` for the others and for an external host. They reach the database
at the address handed to servers (the host's connect address), under the host's
own TLS setting: with a certificate that is verified, and so has to name the
connect address, unless the host is set to accept any or to go without TLS; a
managed host is inside the cluster and is not checked. A database that cannot be dumped fails the backup, and
the message names it: a backup that skipped it would read as one that has it.
Importing an SQL file into a database runs the same way, without needing a
backup target.

**The images of these Jobs are pinned.** Unless you name others, `restic` and
MariaDB run at the digest the release was made with, listed in
[`internal/images/Dockerfile`](../internal/images/Dockerfile), so a tag moved
upstream changes nothing in your cluster; a release of Quetzal brings the newer
ones. A cluster that cannot pull from Docker Hub needs a registry mirror that
serves these digests, or your own images: the backup target's runner image, and
the image of a managed host. An image loaded on the nodes by its tag alone is not
found by its digest. A managed host keeps the digest it was created on, as
upgrading Quetzal restarts no database; to move it to a newer patch, give it an
image (`mariadb:12.3@sha256:…`) of your choice.

**What a backup may use of its node.** The Jobs that back up, restore and import
share their node with games, so each has a limit: 4 GiB of memory and 4 CPUs for
`restic`, 2 GiB and 2 CPUs for each step on a database, and 50 GiB of the node's
disk for the dumps of a server's databases together. An operation that needs
more fails, and its message says which limit it met.

**A server can leave files out of its backups.** A `.quetzalignore` at the root
of its files lists them, one pattern per line, as a `.gitignore` does: `#` for
a comment, `/` in front to anchor a path at the root (`/Engine/`), none to
match at any depth (`*.log`), `!` to take one back. A Steam game's server is
mostly the game itself — gigabytes SteamCMD downloads again on demand — around
a few megabytes of saves, and its backups need only the saves. The list has
the limits Pterodactyl puts on a `.pteroignore` — 32 KiB, 256 patterns, 16
wildcards a pattern — and a list that breaks one, is not UTF-8 text, or holds
a pattern restic cannot read or one with `..`, does not apply: that backup
copies every file, and says why in its message. Each backup records the list it applied. Restoring it makes the
other files the backup's and leaves the paths it left out as they are, so the
game stays in place; on a server that no longer has them, a reinstall brings
the game back. A transfer to another cluster always copies every file.

## Backing up the panel's database

The panel's accounts, servers and settings are in its own database, which the
backups above do not hold. The chart can copy it every night to a volume of its
own and keep the last seven (`databaseBackup.schedule`, `.keep`). The panel goes on
running meanwhile. Make a claim for the copies:

```yaml
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: quetzal-db-backup
  namespace: quetzal
spec:
  accessModes: ["ReadWriteOnce"]
  resources:
    requests:
      storage: 1Gi
```

then set `databaseBackup.enabled=true` and
`databaseBackup.existingClaim=quetzal-db-backup`. Most storage classes leave the
claim `Pending` until the first copy. To take that one now:

```sh
kubectl -n quetzal create job --from=cronjob/quetzal-db-backup db-first
```

- **SQLite** is copied by the panel's image, to a `.db` file. The pod runs on
  the panel's node, where the volume is attached, so not while the panel is
  stopped.
- **PostgreSQL** is dumped by `pg_dump`, to a `.dump` file. It is written in
  the pod first, so the node needs room for one copy, and reaches the volume
  whole. `pg_dump` refuses a
  server of a later major version than its own: on such a server, name a newer
  image in `databaseBackup.postgresImage`. The connection has to be given field by
  field (`db.host`), not as a DSN, which `pg_dump` would show on its command line,
  password included.

A claim of the default storage class is often on the disk the database is on. To
survive the loss of that disk, make it on other storage, such as an NFS share, or
copy the files elsewhere. What fails shows
as a failed Job (`kubectl -n quetzal get jobs`), not in the panel. A copy that
fails, on a full volume for one, leaves the earlier ones as they were and
nothing of its own; an old copy is only deleted once a newer one is whole, so
a full volume stays full until you make room. A copy taken by hand while the
nightly one runs is safe: each is whole, under the name of
the second it was made.

**Keep the encryption key too**, somewhere else: the S3 keys, passwords and 2FA
secrets in a copy cannot be read without it. It is the `quetzal-secretkey`
Secret, or the one `secretKey.existingSecret` names. The copies still hold
password hashes, addresses and names: treat them as private.

To restore, stop the panel (`kubectl -n quetzal scale deploy/quetzal
--replicas=0`), then:

- SQLite: in a pod that mounts both claims as uid 65532 (the one in
  [UPGRADE.md](UPGRADE.md#before-you-upgrade) shows how, here with `quetzal-data`
  writable and `quetzal-db-backup` beside it), delete `/data/quetzal.db-wal` and
  `/data/quetzal.db-shm`, then copy the chosen file over `/data/quetzal.db`. The
  two files belong to the old database, and would damage the restored one.
- PostgreSQL: `pg_restore --clean --if-exists --no-owner --host=<host>
  --username=<user> --dbname=<database> <file>`, as the panel's own account,
  its password in `PGPASSWORD` or a `.pgpass` file: in a DSN on the command line,
  every account of that machine reads it. `--clean` drops what the copy holds
  and nothing else. To go back over an upgrade, restore into an empty database
  instead: a table the later version added would stay, rows included.

Start the panel again on the version the copy was taken with, or a later one.
It then brings the cluster to what the copy says: a server deleted since comes
back, without its files, and one created since is unknown to it. The namespace of
the latter is kept, files included, and the controller's log names it. The same
goes for a managed database host.

## Registering another cluster

Quetzal reaches a remote cluster with a kubeconfig you paste into the panel
(stored encrypted). The easiest kubeconfig to hand over is your admin one, and
that is the thing to avoid: it gives the control plane — and anyone who reaches
it — everything on that cluster.

The cluster form carries the alternative. Open **Prepare the remote cluster**
before registering: it shows a manifest to apply there, creating a service
account with the access Quetzal actually needs and nothing else, followed by the
script that prints a kubeconfig for it. Paste that one instead.

Remote kubeconfigs must embed their token and certificate data. References to
local files (`tokenFile`, certificate/key/CA paths), `exec` plugins and
`auth-provider` plugins are refused, including in previously stored configs.
The locally configured controller credentials are not subject to this uploaded
configuration restriction.

The permissions in that manifest are the same set the chart grants on the
cluster Quetzal runs on, less leader election, which only happens where the
control plane lives. A test keeps the two from drifting apart.

A cluster serves one Quetzal instance, here too: two panels registering it with
this manifest would share its account and the namespaces it creates. The
manifest records the instance it was made for in a ConfigMap that cannot change
(`quetzal-system/quetzal-instance`), so another panel's manifest fails on it
when you apply it. The chart, in turn, refuses a cluster that carries this
manifest; but the manifest cannot see a Quetzal the chart installed: do not
register a cluster that runs a panel of its own.

## Security notes

Worth knowing before you hand accounts to other people.

**The control plane is scoped to the namespaces it creates.** It holds
cluster-wide access only to what is genuinely cluster-scoped — namespaces,
nodes, storage classes. Everything a server needs is a role it grants
itself inside each namespace it makes, so it cannot read a Secret in
kube-system, exec into a pod that is not a game server, or run a workload in
somebody else's namespace.

Handing that role out requires creating RoleBindings, and RBAC can only grant
that cluster-wide — which on its own would let the account bind its own role
anywhere and read everything after all. `admissionPolicy.enabled` closes that:
an admission policy confines those bindings to namespaces Quetzal owns, to its
own role and to its own account, and does the same for creating, relabelling
and deleting namespaces. Those namespaces enforce the Pod Security Standards'
`baseline` level, which the policy keeps the account from lifting: inside them
it creates Deployments, and a privileged or hostPath pod would be root on the
node. Baseline still admits the eggs' root install container; tighten a
namespace to `restricted` yourself and Quetzal leaves it so. A namespace that
exists without that label, which a role without `update` on namespaces keeps
Quetzal from adding, stops its server at that step until you label it or grant
the update. It needs 1.30, as the chart does. A cluster
registered with the manifest the panel offers gets the same policy; on one
older than 1.30, leave the policy out of that manifest and the scoping still
stands, but the escalation becomes possible again — noisily, since creating a
RoleBinding in kube-system is an audited write where reading a Secret is not.

The namespace the chart is installed in is not one Quetzal creates, so nothing
labels it for Pod Security. There the account may only create the Job that
purges a deleted server's backups and that Job's credentials Secret, and a
second admission policy, which the chart installs whatever
`admissionPolicy.enabled` says, refuses it a Deployment there and holds those
Jobs to the `baseline` checks, and a third keeps it to those Secrets.

Still treat the namespace it runs in with care: it holds the database, the
encryption key and every stored credential. If you host for others and want a
hard boundary, register a second cluster and put the game servers there; the
panel keeps running where it is.

**An invitation can create an account.** A server's owner invites people by
email, and the link lets its reader create an account to accept from. That
account may own no server until you allow it and reaches only the servers it
was invited to, but it is an account on your panel: turn this off under
*Admin → Invitations* if only you should make them. Invitations to people who
have an account keep working.

**A new account creates nothing until you allow it.** Accounts have quotas:
how many servers they may own, and the total memory and CPU of those servers.
A new one may own none, with no bound on memory or CPU, so giving it a number
of servers is what opens it; `-1`, an empty field in the panel, removes a
bound. Whatever the quotas, a server created by anyone but an administrator
needs a memory limit: without one its pod may take all of its node's memory,
at the expense of every other server there.

**A server's memory is what the game is given, plus Wings' headroom.** The
memory set is what the node holds for the server, what quotas count, and the
`SERVER_MEMORY` an egg reads; the container may use 15 % more up to 2 GiB,
10 % up to 4 GiB and 5 % beyond, as under Wings, because eggs start Java with
a heap of `SERVER_MEMORY` or 95 % of the container and the JVM needs memory of
its own beyond its heap. Plan a node for the larger figure if its servers run
full. A server's install runs within its limits too, with at least 1 GiB and
one CPU, as Wings gives an installer; one without limits installs without
them.

**Servers on one node share its kernel, and often a user.** Imported eggs run as
the same user id, and Linux counts some things by user: on a node that hosts
several people's servers, raise `fs.inotify.max_user_instances` (128 by default,
which one server can use up) and `fs.inotify.max_user_watches`, and set the
kubelet's `podPidsLimit`.

**A suspended server is frozen for everyone but administrators.** Suspending
one stops it, and until an administrator lifts the suspension its owner and
subusers can look at it and nothing more: they cannot start, change, back up,
restore or delete it, reach its files, databases or console, or change who has
access to it. Its schedules do not run. The server, its data and its backups
stay as they were for whoever looks into why it was suspended.

**Game servers themselves are confined.** Their pods mount no service account
token, and the game itself runs with every capability dropped and no privilege
escalation (an egg's install step is the one exception, covered further down), and their
NetworkPolicy allows DNS and the public internet only — not the cluster network,
not the node, public address included, not your LAN. (An IPv4 address of your
cluster that is neither private nor a node's, such as a public pod range or a
managed API server's, is part of the internet to them.) All of it takes a
network plugin that applies NetworkPolicies (see [Prerequisites](#prerequisites)):
without one, none of this paragraph holds. DNS means the cluster's resolver: its CoreDNS or
kube-dns pods, a cache on the node at a link-local address (NodeLocal
DNSCache and the like), and the resolver address the controller was given.
If your pods are pointed at a resolver elsewhere, on the LAN say, add its
address to `egressAllow`, or the servers will not resolve names. A database host is reachable because it is granted
explicitly: a managed one, in the namespace that holds nothing else, and an
external one at a private address on its database port only, however it is
named — a Service of the cluster in full
(`<service>.<namespace>.svc.cluster.local`), a name on your LAN, looked up again
every minute, or an address. Link-local and loopback addresses, where the cloud
metadata endpoint lives, never get through. Anything else on a private address
needs `egressAllow`. So are the servers a server was given to reach (its settings, *Reachable
servers*): a proxy and the servers behind it, which then need not be exposed.
Only someone who may change both servers can link them, on one cluster, and a
server reached this way still admits nothing but its game ports.

**The databases of a host share its disk.** MariaDB and MySQL have no size limit
for one database, so a server that fills the volume of a managed host (1 GiB
unless you chose otherwise) or the disk of an external one stops the writes of
the others. Give a host only to servers whose owners you trust with that, or one
host each; size it with room to spare, and watch how full it is. The connections,
the temporary files and the number of databases of a server do have limits.

**The `templates` admin permission is the powerful one.** An install script runs
as root, because that is what Pterodactyl egg scripts expect (they run `apt` and
`apk`), and Wings does the same. It keeps the capabilities package managers need
and drops the ones they never use — `NET_RAW` above all, so a compromised script
cannot spoof or sniff on the node's network — and it has no API credentials and
no cluster network. It is root in its own container and nowhere else, but grant
the permission accordingly, and do not import eggs you have no reason to trust.

An egg's install script runs as its own process, the way Wings runs it, and not
inlined into the logic around it. That matters for a reason worth knowing if you
write eggs: a top-level `exit` in the script -- including a bare `exit`, which
takes the status of the line before it and so is usually 0 -- would otherwise end
that logic too, skipping the record that the install happened and the handover of
the files to the server's user. The script decides its exit status; Quetzal
decides what that means.

An install also has a deadline: six hours, after which it is stopped and the
server goes to Error with the reason in its setup log. That is far longer than
any install should take — a SteamCMD download of a large game legitimately runs
for hours — and exists so a script that hangs (a download from a host that no
longer answers) ends somewhere instead of leaving the server in Installing for
good. A stopped install is not recorded as done, so it runs again on the next
start.

**Brute-force counters live in the database**, so they survive a restart and are
shared by every replica: the configured limit is the limit, not the limit times
the number of pods. If the database is unreachable the limiter falls back to
counting in memory — still limited, just per-process.

**Someone guessing at an account does not lock its owner out.** Ten failed
sign-ins in fifteen minutes hold an account back, but only for browsers that
have never signed in to it: one that has keeps a cookie saying so, and ten
attempts of its own. Whoever hammers `admin` from the Internet blocks
themselves and every other stranger, not the administrator at their usual
browser; a first sign-in from a new one waits out the window. A new password
makes every other browser a stranger again. Each address also gets sixty
attempts per fifteen minutes across all accounts, an IPv6 address counting with
the rest of its /64, and signing in does not reset that count. The cookie is
signed with the secret key; without one, a restart forgets which browsers were
known.

**Delegated admin roles stop short of the privilege system.** A scoped admin
never reaches an account that outranks it: granting admin status, assigning
roles, and resetting, deleting or clearing the two-factor of any account with
admin standing are all superadmin-only. So is changing the SMTP settings and the
public URL, which the `settings` permission can read but not write -- whoever
picks the mail relay reads every password reset link the panel sends, which
would otherwise be a way to take the superadmin's account.

An ordinary account given a role, or made superadmin, starts afresh: its sessions
and keys end, and an address nobody confirmed is removed. Its password stays, and
its second factor. Whoever holds the `users` permission may have set that password,
so have the account's owner change it, or reset it yourself, once it has its role.

**Nor does a delegated role reach every tenant's data by a side road.** What
decides where that data goes, or which code handles it, is the superadmin's:

| Permission | Its holder still manages | Superadmin only |
|---|---|---|
| `settings` | how many backups are kept, the network settings | the backup target: its address, keys, repository password and runner image |
| `clusters` | naming, testing and removing clusters, their storage class and hostname | registering a cluster, replacing its kubeconfig |
| `database-hosts` | registering, testing, sizing and deleting hosts | the image of a managed host, the address of one that holds databases |

**You can require a second factor.** Admin → Two-factor policy sets it to off,
administrators only, or everyone. Turning it on locks nobody out: a covered
account still logs in and keeps its session, but reaches only its own profile,
the enrolment endpoints and logout until it has a factor, and the panel shows
the enrolment page rather than a wall of refusals. Its API keys are refused
meanwhile, so automation running under an account without a second factor stops
until that account enrols; the card says how many accounts and keys a policy
would hold back before you save it. You need a second factor yourself before you
can require one. Changing the policy is superadmin-only, for the same reason as
the mail relay — it decides who gets in.

**Locked out by wrong two-factor codes.** Thirty wrong codes in a week, or a hundred
in a month, given with the right password, close an account to browsers that never
signed in to it (`two_factor_locked`), for up to a week or a month. Recovery codes
are refused as well. Sessions already open go on, and a browser that signed in
before has a count of its own. The ways back in:

- sign in from a browser that signed in before;
- have another administrator press "Reset 2FA" beside the account, in Admin: a
  superadmin, if the account has admin standing;
- set a new password by mail, when the panel can send any: the week's count starts
  again, not the month's;
- for a lone superadmin with none of these, clear the counts in the panel's
  database. They cover every account, and nothing needs a restart:

  ```sql
  DELETE FROM rate_counters WHERE key LIKE '2fa%';
  ```

Whoever gave those codes had the password: change it once you are in.

**Changing a password ends the account's other sessions.** Both the self-service
change and an admin reset, keeping only the client that asked. It is the thing
people do when they believe a session was stolen, so it has to be the thing that
works. API keys are separate credentials and survive it: delete them too if they
may be compromised.

**What each of a server's permissions allows.** `view` is its page: its state,
address and resource usage, and the lists of its backups, schedules and
activity -- a backup's message says what failed, never where the backups go;
the database's own error takes `databases`, and the `.quetzalignore` a backup
applied takes `files`.
Everything else needs its own permission: `power` to start, stop, restart or
kill it; `console` for the live console and the setup log, commands included;
`schedules` to manage its scheduled tasks; `backups` to take, restore and
delete backups; `files` for its files, in the panel and over SFTP; `settings`
for its variables, resources, ports, exposure, hibernation and reinstall;
`databases` for its databases and their passwords; `delete` to delete it. The
server's Access tab says the same next to each one. Two actions take two of
them: restoring a backup's databases takes `databases` as well as `backups`,
and importing an SQL file into a database takes `files` as well as
`databases` -- the file's content ends up readable in the database. The
startup command itself is the administrators' (the servers permission); a
server's `settings` edit its variables.

**A subuser's permissions bound what their schedules may do.** A scheduled task
is checked against the permission the action itself needs — `console` for a
command, `power` for start/stop/restart, `backups` for a backup — so `schedules`
is not a way around them. Switching a schedule off needs nothing more than
`schedules`, so anyone who can manage them can stop one misbehaving. Note that a
schedule keeps the permissions it was written with: revoking someone's console
access does not disable the schedules they already made, so review a server's
schedules when you take a permission away. The same goes for `databases`: whoever
held it could read the databases' passwords, which stay valid. The server's
activity says so; rotate them from the Databases tab.

**An API key carries what its owner can do, short of taking the account.** There
is no per-key scope today, so a key minted by an admin is an admin key. What decides
who owns the account needs a signed-in session: a key cannot change the account's
address, change its password, set up or switch off two-factor, or make and delete API
keys and SFTP keys (403). Nor can a superadmin's key change what decides it for
every account: admin standing and roles, the email settings and the security settings. A session changing the address is asked for the
password, and the two-factor code if the account has one, and the old address is
mailed a notice. A password reset, the way an account is taken back, also deletes the
account's API keys and SFTP keys. Treat a key as the account's other credential
and delete keys you no longer use.

**Metrics are on a port the Ingress does not publish.** The apiserver serves
`/metrics` on container port 9091 and the controller on 9090, and the Service
carries neither — the panel's own port is published at `/` prefix, so anything
served beside the panel is readable by anyone with the URL. Scrape them
in-cluster (a PodMonitor, or Prometheus pod annotations). There is no
authentication on those ports: keep them pod-local.

**What the controller reports about itself** (port 9090): `quetzal_controller_ticks_total`,
`quetzal_controller_last_tick_duration_seconds` and `quetzal_controller_last_tick_timestamp_seconds`
for the resync loops, one per cluster (the count is of all their passes, the other two
are those of the slowest cluster that answers); `quetzal_controller_step_duration_seconds{step}` and
`quetzal_controller_step_errors_total{step}` for each step of a pass (reconcile,
schedules, transfers, backups, hibernation, SFTP activity, plus the servers whose
reconcile failed and the namespaces whose collection failed);
`quetzal_controller_leader`, which is 1 on the replica that runs the loop; and
`quetzal_controller_seconds_since_progress`, how long ago the loop last finished a step
or a server. Alert on `time() - quetzal_controller_last_tick_timestamp_seconds` growing
past a few resync periods, and on `rate(quetzal_controller_step_errors_total[10m]) > 0`.
`/healthz` on that port follows the loop: a leading controller that has made no progress
for ten minutes answers 503, and the chart's liveness probe then restarts it. Every step
and every server of a pass counts as progress, and a controller waiting for its next pass
(a `resync` of fifteen minutes, say) is healthy, as is a replica that is standing by.

**A cluster that does not answer** holds up nothing but its own servers: the panel shows
it as unreachable, the controller logs it once, and its servers are left as they are. It
is asked again after a resync, then less and less often, up to every two minutes.

**SFTP drops a connection that does not authenticate**, within 15 seconds, and
keeps at most 64 of them: one more takes the place of the oldest, of the address
that has the most. Signed in, an account has at most 11 connections and 11
sessions on a server at once, and a server 16 in all; a client that goes over is
told so. The SFTP server runs beside the file manager in the server's
data-manager pod — the one that holds its volume whether the game runs or not —
published on a NodePort, and these limits keep it within its own memory limit
(128 Mi). A flood can still slow SFTP down for as long as it lasts; the game
server, in a pod of its own, keeps running. What a session changes -- an upload,
a deletion, a rename -- is written to the sidecar's log, which the controller
reads into the server's activity (`sftp.write`, `sftp.delete`, ...) under the
account that made it.

**An address an account gives itself is confirmed by a link** mailed to it,
valid for a day, once the panel can send mail (SMTP and the public URL set).
Until it is opened the account keeps the address it had, and password resets go
there. An address an administrator writes, or one given while the panel could
not send mail, is taken as given and marked unconfirmed; its owner can have it
confirmed from their account page. An invitation's address is confirmed by the
invitation itself.

**Registering another cluster**: use the manifest the cluster form offers rather
than an admin kubeconfig. See above.

## Uninstall

```sh
helm uninstall quetzal -n quetzal
```

removes the panel. What it leaves, on purpose or because Helm never knew it:

- **The panel's database and its key**: the PVC `quetzal-data` (with SQLite)
  and the Secret `quetzal-secretkey` (for a release named `quetzal`), kept so that a reinstall under the same
  release name finds every account and server again. Delete both to start
  over; the key without the database is of no use, and the database without
  the key cannot be read.
- **Every server's namespace** (`quetzal-srv-*`) and every managed database's
  (`quetzal-db-*`), with their volumes: the controller made them, not Helm.
  Deleting a server in the panel first deletes its namespace; whatever is left
  afterwards carries the label `app.kubernetes.io/managed-by=quetzal`:

  ```sh
  kubectl get namespaces -l app.kubernetes.io/managed-by=quetzal
  kubectl delete namespaces -l app.kubernetes.io/managed-by=quetzal   # the servers' data goes with them
  ```

- **On a cluster registered with the setup manifest**, the namespace
  `quetzal-system`, its service account and the ClusterRoles the manifest
  made: delete them with the same manifest, `kubectl delete -f <manifest>`.
- **The backups** in the S3 bucket, which are yours to keep or delete.

## Verify

```sh
kubectl -n quetzal get pods           # quetzal-… 2/2 Running (apiserver + controller)
curl https://quetzal.example.com/api/healthz   # {"status":"ok"}
curl https://quetzal.example.com/api/version   # build info
```

The panel footer and `GET /api/version` both report the running build, so you can
confirm the deployed version at a glance.
