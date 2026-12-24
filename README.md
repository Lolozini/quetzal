<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/brand/quetzal-lockup-dark.svg">
  <img alt="Quetzal" src="docs/brand/quetzal-lockup.svg" width="360">
</picture>

[![Docs](https://img.shields.io/badge/docs-lolozini.github.io%2Fquetzal-C8553D)](https://lolozini.github.io/quetzal/)
[![CI](https://github.com/lolozini/quetzal/actions/workflows/ci.yml/badge.svg)](https://github.com/lolozini/quetzal/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/lolozini/quetzal)](https://github.com/lolozini/quetzal/releases/latest)
[![License: AGPL v3](https://img.shields.io/badge/License-AGPL%20v3-blue.svg)](./LICENSE)
[![Image](https://img.shields.io/badge/ghcr.io-lolozini%2Fquetzal-2496ED?logo=docker&logoColor=white)](https://github.com/lolozini/quetzal/pkgs/container/quetzal)

**Quetzal is a Kubernetes-native control plane and web UI for hosting game
servers** — a self-hosted alternative to Pterodactyl/Pelican that runs your
servers *directly on Kubernetes*, with no node agent to install.

Point it at a cluster, open the panel, and deploy Minecraft, Valheim, or
anything you can describe with a template — or import the
[Pterodactyl/Pelican egg](https://github.com/pelican-eggs) you already use.

<img alt="A Minecraft server in Quetzal: its address, live CPU, memory and network graphs, the power controls and the hibernation settings" src="docs/screenshots/server.png" width="880">

---

## Why Quetzal?

Pterodactyl (and its fork Pelican) run a **Wings** daemon on every node to drive
Docker, manage lifecycles, and proxy consoles. Quetzal deletes that whole layer:

> **Kubernetes *is* the daemon.** The panel talks to the Kubernetes API; the
> kubelet runs the containers, the `attach`/`logs` subresources are the console,
> and a controller reconciles your intent into native objects (Deployments,
> Services, PVCs, Secrets, NetworkPolicies). No Wings to install, patch, or babysit.

That gives you, for free, what a bespoke daemon has to reimplement: scheduling
and bin-packing across nodes, self-healing, rollouts, storage classes, RBAC,
network policy, and a multi-cluster API.

- **Game-agnostic.** Minecraft is just one example. Anything that runs in a
  container image and can be configured by environment + files is a first-class
  citizen — described by a **template** (Quetzal's "egg").
- **A migration path, not a rewrite.** Import your existing **Pterodactyl/Pelican
  eggs** as-is (variables, startup, install scripts, `config.files`) — paste the
  JSON or YAML, or fetch it from a URL (a GitHub/GitLab file page link works) —
  then move each server's files in with the file manager or SFTP. See the
  [migration guide](docs/MIGRATING.md).
- **Multi-tenant and secure by default.** Namespace-per-server, NetworkPolicy,
  hardened `securityContext`, encrypted secrets, scoped subusers and admin roles.
- **Self-hostable, no lock-in.** SQLite or PostgreSQL (its server given field
  by field or as a DSN, TLS included), any storageClass (a local provisioner
  for single-node), any S3-compatible backup target, AGPL-3.0.
  Nothing hardcoded to one environment.

### Compared with Pterodactyl and Pelican

| | Pterodactyl / Pelican | Quetzal |
|---|---|---|
| On each node | the Wings daemon and Docker | nothing to install |
| Where a server runs | on one node, chosen when it is created | where the Kubernetes scheduler places it |
| Server data | on that node's disk | on a volume from any storage class |
| Network isolation | one Docker network shared by the node's servers | a namespace and a deny-by-default NetworkPolicy per server |
| Console | served by Wings | the Kubernetes `attach` and `logs` APIs |
| Game definitions | eggs | templates, and eggs imported as they are |
| Upgrading | the panel, then Wings on every node | one Helm release |

---

## Quickstart

> **Prerequisites:** a Kubernetes 1.30+ cluster + `kubectl`, [Helm](https://helm.sh) 3.8+,
> and a storage class (a local provisioner like local-path for single-node). Optional:
> metrics-server for CPU/RAM graphs. Nodes can be amd64 or arm64, but many games
> only exist for amd64: see [CPU architectures](docs/INSTALL.md#cpu-architectures).

```sh
helm install quetzal oci://ghcr.io/lolozini/charts/quetzal \
  --namespace quetzal --create-namespace \
  --set ingress.enabled=true --set ingress.host=quetzal.example.com \
  --set ingress.tls=true --set ingress.tlsSecretName=quetzal-tls
```

`quetzal-tls` is the Secret holding the host's TLS certificate (cert-manager can
issue it). If TLS ends at a proxy in front of the cluster instead, leave
`ingress.tls` off and set `secureCookies=true`: never serve the panel over plain
HTTP. See [Install](docs/INSTALL.md#install-with-helm).

Open the panel and complete the first-run admin setup: it asks for a setup code,
which the panel prints in its log until the first account exists, then create
your first server.

```sh
kubectl -n quetzal logs deploy/quetzal -c apiserver | grep "setup code"
```

Images are published to GHCR — `ghcr.io/lolozini/quetzal:latest` (rolling `main`)
and `:vX.Y.Z` (releases; pin one in production).

The full documentation is at **[lolozini.github.io/quetzal](https://lolozini.github.io/quetzal/)**.
Guides: **[Install](docs/INSTALL.md)** · **[Upgrade](docs/UPGRADE.md)** ·
**[Troubleshooting](docs/TROUBLESHOOTING.md)** · **[Limits](docs/LIMITS.md)** ·
**[Changelog](CHANGELOG.md)** · all chart options in
[deploy/quetzal/values.yaml](deploy/quetzal/values.yaml).

---

## Features

| Every server and its state | The live console | Templates and imported eggs |
|---|---|---|
| [<img alt="The server list, with each server's state and address" src="docs/screenshots/servers.png">](docs/screenshots/servers.png) | [<img alt="The console of a Minecraft server" src="docs/screenshots/console.png">](docs/screenshots/console.png) | [<img alt="Creating a server: the template list, with eggs imported from Pelican" src="docs/screenshots/new-server.png">](docs/screenshots/new-server.png) |

### Deploy & run
- Create servers from templates, which are the Pterodactyl/Pelican eggs you
  import; start / stop / restart / kill, the game given its template's stop
  command before its pod goes — on a stop, a restart, or a new setting. A
  running server keeps the template version it started with until it
  restarts.
- **Images are looked up at every start**, as Wings pulls them: a fix published
  under the same tag reaches the server on its next start, and a registry that
  does not answer leaves the image it ran last.
- Edit startup variables and CPU/RAM limits after creation (validated against the
  template; secrets preserved). An administrator can give one server a **startup
  command of its own** — an argument its egg has no variable for — without
  copying the template; the panel marks it, and one click goes back to the
  template's.
- **Reinstall** on demand, without surprise re-installs on normal restarts:
  over the server's files, after deleting them all, or **clean** — everything
  deleted but the paths it keeps, by default the world, settings and player
  lists of a Minecraft server. That is how a modpack is updated: give it the
  new version, reinstall clean, and the mods and scripts the old version
  shipped and the new one dropped are gone while the world stays. The panel
  shows what will be kept and deleted before anything is, and remembers the
  list for next time.
- **Hibernation**: scale idle servers to zero and **wake them on connect** — a
  lightweight TCP "wake-and-drop" mode (no latency, real client IP when awake) or
  an always-in-path TCP+UDP proxy mode (so UDP games can auto-sleep too). A
  Minecraft Java server wakes only for a player joining: the server list shows
  it asleep, and port scanners wake nothing. Other games are not woken by a
  port scan or a server-list query (Steam, Minecraft Bedrock, whose list shows
  the server asleep) but by any other connection, so a server on the internet
  still wakes for the odd probe. The proxy holds 256 TCP connections and 2048 UDP
  flows in all, and a server can lower how many one source address (one /64 for
  IPv6) may take; by default one address may take them all, so players behind a
  Velocity or BungeeCord proxy or a NAT are never turned away. When every UDP
  flow is taken, one the game server is not answering gives its place to a
  newcomer: datagrams from forged addresses cannot keep players out, and in
  the same way a TCP connection the server is not talking to gives way to a
  new one when all 256 are taken.

### Console, files & SFTP
- Live **console** over WebSocket — log stream + stdin via the Kubernetes
  `attach` subresource (no RCON server, no sidecar).
- **File manager**: browse, edit, upload, rename, delete, download folders as
  `.tar.gz`, and upload an archive (a world, a modpack, a backup from another
  panel) that's extracted into the volume.
- Opt-in **SFTP** per server, authenticated by users' SSH public keys; what a
  session changes shows in the server's activity under the account that made it.
- The **file manager and SFTP both stay available whether the server is running
  or stopped** — a small always-on data-manager pod mounts the data volume, with
  the game pod co-located so they share the volume on one node.

### Networking
- Publish in-cluster (ClusterIP), on node IPs (**NodePort** from a managed port
  pool), or via a **LoadBalancer**, an administrator's choice — TCP **and** UDP.
- `externalTrafficPolicy: Local` by default so the game sees the real player IP;
  provider-neutral Service annotations (external-dns, MetalLB, …), edited by an
  administrator in the panel.
- Publish a **hostname instead of a node IP** (panel-wide, or per cluster) so
  players and SFTP clients get a stable, memorable address.
- A **public address per server** for what sits between players and the
  cluster: behind a router forwarding 9987 to node port 30025, the panel shows
  `ts.example.org:9987`, not the node port.
- A port can serve **TCP and UDP on the same number** (a Minecraft query, a
  Source RCON), sharing one external port.
- **Proxies and their servers**: a server can be given others to reach inside
  the cluster, so a Velocity or BungeeCord proxy reaches the servers behind it
  while they stay off the internet.

### Data & backups
- **Backups & restore** to any S3-compatible target via **restic** (dedup,
  encryption, retention) — one-shot Jobs, credentials encrypted at rest. A
  restore runs on a stopped server, which cannot start again until it is done;
  one still waiting can be cancelled.
- **`.quetzalignore`** at the root of a server's files leaves paths out of its
  backups, `.gitignore` style: a Steam game's backups keep its saves, not the
  gigabytes of game SteamCMD downloads again. A restore leaves those paths as
  they are.
- Deleting a server **destroys its data volume** along with it, so nothing is
  left orphaned — download what you need to keep first. Its snapshots go too:
  the panel purges them from the backup bucket, and logs a purge that fails.
- Deleting a single backup **removes its snapshot from the repository**, not just
  the row in the panel, so the data really goes.
- **Per-server databases**: provision a MySQL/MariaDB database + scoped user from
  the panel, against a registered **external** host *or* a **managed MariaDB**
  Quetzal deploys and owns in-cluster. **Backups take them along**: each backup
  holds a dump of the server's databases next to its files, and a restore can
  load them back. **Import an SQL dump** made elsewhere into one — a TeamSpeak
  or plugin database moving in — from the server's files.

### Automation
- **Scheduled tasks** (cron) as ordered **chains** — e.g. *warn players → wait
  30s → stop → backup → start* — with per-step delays and continue-on-failure.
  A backup step ends when its backup does, and a backup waits for a stopping
  server to be down, so that chain copies a stopped world. To copy a Minecraft
  world without stopping it: `save-off`, `save-all flush`, backup (continue on
  failure), `save-on`. Each run is recorded in the activity log.
- **Notifications** to **Discord**, **HMAC-signed webhooks**, or **email/SMTP**
  on events (up / crash / idle-sleep / power / backups), global or per-server,
  delivered from a durable event outbox; past 20 an hour from one owner's
  servers, an email or Discord channel gets a summary instead of one message each.

### Multi-tenant & access control
- Per-server **ownership** and **subusers** with scoped permissions, added by
  username or **invited by email**, account creation included.
- **Granular admin roles**: delegate management of servers, users, templates,
  clusters, database hosts, notifications, settings, or the audit log — without
  handing out full control.
- Admin **suspend**, per-user **quotas**, an append-only **audit log**, and
  **API keys** for the documented REST API.
- **Two-factor auth** (TOTP, set up by scanning a QR code, + recovery codes) and **self-service password reset**
  by email, to an address its owner confirms by a link.

### Security by default
- Namespace-per-server, deny-by-default **NetworkPolicy**, hardened
  `securityContext`, **no ServiceAccount token** in game pods, per-namespace
  **ResourceQuota**.
- Secrets (S3/SMTP creds, server secret env, 2FA, kubeconfigs) **encrypted at
  rest**; never stored in clear text.
- Login/2FA **rate-limiting**, **CSRF** protection, secure cookies.

### Operations
- **Multi-cluster**: register clusters by kubeconfig (encrypted) and pick a
  deploy target per server; the controller reconciles each against its own
  cluster. **Transfer a server between clusters** (data moves via the backup
  target, with clean rollback on failure).
- Controller is **leader-elected**; Prometheus `/metrics`, health probes, and a
  `GET /api/version` build-info endpoint.
- **Documented API**: OpenAPI 3.0 at `/api/openapi.yaml`, browsable at `/api/docs`.
- **Internationalized UI** (English + French; adding a language is one file).

---

## How it works

The **database is the source of truth.** The API server writes your *desired
state* to the DB; a leader-elected controller reconciles it into native
Kubernetes objects and writes *observed status* back. There are **no CRDs** — the
control plane owns its own schema and stays portable across clusters.

```
Browser ──HTTP/WS──▶  api-server  (UI · REST/WebSocket · console proxy)
                          │ writes desired state
                          ▼
                    ┌───────────┐   reconcile    ┌──────────────────────┐
                    │    DB     │ ◀────────────▶ │  controller (leader) │
                    │ (truth)   │   status back  └──────────┬───────────┘
                    └───────────┘                           │ Kubernetes API
                                                            ▼
                       namespace per server:
                       Deployment · Service · PVC · Secret · NetworkPolicy
```

- **One game pod per server**, beside an always-on data-manager pod that
  holds its volume for the file manager and SFTP, and, while it sleeps, a
  small activator; no per-game side pods. The live console is the Kubernetes
  `attach` (stdin) + `logs` (stdout) subresources.
- **Templates are eggs.** A template declares images, variables (env), startup,
  ports, lifecycle, install script, and `config.files`. Importing a Pterodactyl
  egg maps it onto this model; `config.files` are rendered at startup
  (properties/json/yaml/ini/xml) so imported eggs configure themselves.
- **A new install starts with four built-in templates** (Minecraft with Paper or a
  CurseForge modpack, Valheim, a generic container). For any other game, import its
  egg from your Pterodactyl panel or straight from
  [Pelican's repositories](https://github.com/pelican-eggs) by URL (see
  [Import the eggs](docs/MIGRATING.md#1-import-the-eggs)).

---

## Project status

Quetzal is **young but feature-complete across its roadmap** (phases 0–6:
foundations → MVP → networking/observability → schedules/backups → multi-tenant
→ hibernation → multi-cluster, plus the features listed above). It has a unit +
end-to-end test suite that runs on a real `kind` cluster in CI.

It is **pre-1.0 and not yet battle-tested in production** — expect rough edges,
and pin a released image tag rather than `latest`. Issues, feedback, and eggs are
very welcome.

---

## Contributing

Bug reports, eggs that don't import cleanly and pull requests are welcome; see the
[contributing guide](CONTRIBUTING.md). Ask questions in
[Discussions](https://github.com/Lolozini/quetzal/discussions), and report
vulnerabilities privately as the [security policy](SECURITY.md) explains.
Everyone taking part follows the [code of conduct](CODE_OF_CONDUCT.md).

---

## License

Copyright (C) 2026 Lolozini.

Quetzal is free software under the **GNU Affero General Public License v3.0 or
later** ([AGPL-3.0-or-later](./LICENSE)). In particular, if you run a modified
version to provide a service over a network, you must offer that service's users
the corresponding source code of your modified version.

The fonts bundled with the web UI ([web/public/fonts](web/public/fonts)) are under
the SIL Open Font License 1.1, with their license texts alongside. The logo and
how to use it are in the [brand guide](docs/brand/README.md).
