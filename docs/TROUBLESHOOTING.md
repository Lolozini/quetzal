# Troubleshooting

Start with the server's page in the panel. The line under its name says what
Quetzal sees, and the **Setup log** and the **Console** hold what the install
and the game wrote. The commands below go further. A server's objects are in a
namespace of its own, `quetzal-srv-<slug>`, where the slug is its name and a
short suffix; `kubectl get namespaces | grep quetzal-srv-` lists them, and the
game runs there as the Deployment `server`.

```sh
NS=quetzal-srv-<slug>
kubectl -n $NS get pods,pvc,events --sort-by=.metadata.creationTimestamp
kubectl -n $NS logs deploy/server -c server --tail=100
```

## A server does not start

### It stays on "Installing"

The template's install script is running. A large modpack or a Steam game takes
several minutes: the setup log refreshes as it goes.

### It is in "Error": the install failed

The message gives the step and its exit code; the setup log gives the reason,
usually in its last lines. Quetzal keeps the output of the last install, so it
can still be read once the server is stopped. Kubernetes tries the step again,
with longer and longer waits.

- **A download failed**: a wrong version or file ID in the server's variables,
  or a site the cluster cannot reach.
- **`No space left on device`**: the volume is too small for the game.
- **`Killed`, or exit code 137**: the install ran out of memory.

After changing the variables, use **Reinstall** in the server's settings.

### It stays on "Starting"

The message names what is missing:

| Message | What it means |
|---|---|
| `cannot pull the image …` | The rest of the message says why: a tag that does not exist, a private registry, a rate limit, a registry the nodes cannot reach. |
| `no node can run it: …` | No node has the CPU or the memory the server asks for, or none fits its placement. Lower its limits, or free some room. |
| `no node can hold its data: …` | Its volume is on a node that cannot take it, or has not been created. See the next section. |
| `the node …, which holds its data, is not responding` | Its volume is local to a node that is down. It starts once the node is back. |
| `the cluster refuses to create its pod: …` | A quota of the namespace, or an admission policy of the cluster. |
| `waiting for "…" in the console` | The game is up and has not printed the line that says it is ready. After 30 minutes the server is shown Running anyway: the template's startup line may be out of date. |

With no message at all, a volume that cannot be mounted is the likely cause.
Quetzal does not read the cluster's events, where Kubernetes reports it:

```sh
kubectl -n $NS describe pod -l quetzal.dev/server | grep -A15 '^Events'
```

### Its volume stays "Pending"

```sh
kubectl get storageclass
kubectl -n $NS describe pvc data
```

The cluster needs a storage class: a default one, or the one set for the cluster
under Administration → Clusters. A class whose binding mode is
`WaitForFirstConsumer` creates the volume only once a pod needs it, so Pending
is normal for a moment.

### It is "Crashed"

The game stopped with an error, and Kubernetes starts it again. The message gives
its exit code and, to those who hold the console permission, the last error of
its log.

- **`the game ran out of memory`**: raise the server's memory. For a Java game,
  leave some above the heap (`-Xmx`): the JVM uses more than its heap.
- **A Java version error** (`UnsupportedClassVersionError`): choose another image
  in the server's settings.
- **A Minecraft server that stops at once**: accept the EULA in the settings.

The previous run's log, once the game has started again:

```sh
kubectl -n $NS logs deploy/server -c server --previous --tail=100
```

## A server runs, but nobody can join

- **It is not published**: a server exposed as ClusterIP is reachable only inside
  the cluster. Choose NodePort or LoadBalancer on its page.
- **The port players use** is the one its page shows, not always the game's own:
  a node port is between 30000 and 32767 by default.
- **A firewall, or the router**, must let that port through to the node, in the
  protocol the game uses (many use UDP).
- **A load balancer without an address** means that nothing in the cluster hands
  them out: a cloud does, a cluster of your own needs something like MetalLB.
- **It was asleep**: a hibernated server wakes at the first connection, and the
  game takes its usual time to start. Try again once its page says Running.

## A backup fails

The reason is on the backup's line in the panel. Most come from the target ("Backup
target", on a server's Backups tab): a bucket that does not exist, a key without the rights listed in
[Backup target](INSTALL.md#backup-target-s3), or an endpoint that the cluster
cannot reach. The password of the repositories cannot be recovered: changing it
makes the existing backups unreadable.

A backup that stays Pending waits for the server: for a transfer or a restore to
end, or for its data to be free.

## A server moved, and its old cluster is away

A server moved to another cluster runs there while its old copy, stopped, waits to
be deleted from the first one. If that takes more than ten minutes, a banner names
it to administrators and the server's activity says so; `GET /api/transfer-copies`
gives the reason. If the cluster is gone for good, remove it from **Clusters**: the
panel then stops looking for the copy, which nothing deletes any more.

## The panel itself

```sh
kubectl -n quetzal get pods
kubectl -n quetzal logs deploy/quetzal -c migrate       # the database, at start
kubectl -n quetzal logs deploy/quetzal -c apiserver
kubectl -n quetzal logs deploy/quetzal -c controller    # what it does to the servers
```

- **The first-run page asks for a setup code**: the `apiserver` log has it.
- **Nothing changes when a server is started or edited**: the controller does
  that work. Look at its log, then at its [metrics](INSTALL.md#security-notes).
- **The session is lost at each request, or the console does not open**: the
  reverse proxy in front of the panel must pass the `Host` header and WebSocket
  upgrades. With `secureCookies`, the panel works over HTTPS only.
- **No password-reset mail**: Administration → Email has a test button. The
  panel's public address must be set too, since the link is built from it.

## Asking for help

Open an [issue](https://github.com/Lolozini/quetzal/issues) or a
[discussion](https://github.com/Lolozini/quetzal/discussions) with the version
(`/api/version`, or the panel's footer), the version of Kubernetes, the message
the panel shows, and the end of the log concerned. Read the log before you post
it: a game or an install script can print a password. For a vulnerability, follow
[SECURITY.md](../SECURITY.md) instead.
