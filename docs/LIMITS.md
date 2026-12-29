# Limits

What Quetzal holds an account, a server or a request to, so that one of them does
not take what the others need. They are well above normal use. Those marked
**setting** can be changed; the others are fixed.

What was saved before a limit existed is kept, and works, unless a line says
otherwise: only adding or changing something is refused. The API answers with the
code in the last column (`ErrorCode` in its description, `/api/docs`), and the
panel says it in the reader's language.

A code ends in `_limit_reached` when there is no room for one more, `_too_long`
or `_too_large` when one thing is over its size, and `_too_many` when one request
holds too many.

## Accounts

| What | Limit | Refused with |
|---|---|---|
| SSH keys | 50 | `ssh_key_limit_reached` |
| One SSH key | 4 KiB | `ssh_key_too_large` |
| API keys | 50 | `api_key_limit_reached` |
| Name of a key | 190 characters | `name_too_long` |
| Email address | 190 characters | `email_invalid` |
| Servers, memory, CPU, storage | **setting**: the account's quotas | `quota_servers`, `quota_memory`, `quota_cpu`, `quota_storage` |
| Unfinished uploads | 20 | `upload_limit_reached` |
| File operations under way | 32 | `file_request_limit_reached` |
| Consoles open | 20 | `console_limit_reached` |

The last two are counted by each replica of the panel.

## Signing in

| What | Limit |
|---|---|
| Wrong passwords for an account, from new browsers | 10 in 15 minutes |
| The same from a browser that signed in to it before | 10 in 15 minutes, counted apart |
| Attempts from one address | 60 in 15 minutes |
| Wrong two-factor codes with the right password | 30 in a week, 100 in a month (`two_factor_locked`) |
| Password reset mails | 3 an hour for an account |
| Invitations sent | 20 an hour for an account |

Beyond them the answer is 429 (`rate_limited` unless another code is given).

## Servers

| What | Limit | Refused with |
|---|---|---|
| Name | 190 characters | `name_too_long` |
| A memory, CPU or storage amount | `1Pi` | `quantity_out_of_range` |
| Data volume, for someone who does not administer servers | **setting**: `maxVolumeSize`, 100Gi | `volume_too_large` |
| Written outside the volume, by the game and by its install | **setting**: `scratchLimit`, 10Gi each | the server is stopped and started afresh |
| One variable | 32 KiB | `variable_too_large` |
| All variables together | 128 KiB | `variables_too_large` |
| Startup command | 8 KiB | `startup_too_long` |
| Ports, for someone who does not administer servers | 32 | `ports_too_many` |
| Servers it may reach | 32 | `reach_too_many` |
| Open invitations | 50 | `invitation_limit_reached` |

Someone with `settings` on an administrator's server lowers its memory and CPU
limits and does not raise them (`limits_owner_only`).

## Files and SFTP

| What | Limit | Refused with |
|---|---|---|
| Copies, archives and extractions under way on a server | 3 for an account, 6 in all | `file_job_limit_reached` |
| One uploaded file | 64 GiB | `upload_size_invalid` |
| Name of a file | 255 bytes | `file_name_invalid` |
| SFTP connections, and sessions, on a server | 11 for an account, 16 in all | the client is told |
| Files open in an SFTP session | 128 | the client is told |
| SFTP connections that have not signed in | 64 | the oldest leaves |

- **An operation under way is stopped within five seconds** when its account loses
  the files, or the server is suspended, if it streams: a download, an upload, a
  listing. A copy, a move, a deletion, an archive or an extraction is checked just
  before it starts, and then runs to its end: the place it takes among the six is
  free only then.
- One that streams goes on through a restart of the panel's database, for up to two
  minutes without an answer from it (`file_access_unchecked`).
- An archive extracted from the page is written beside its contents first: the
  volume needs room for both.

## Databases

| What | Limit | Refused with |
|---|---|---|
| Databases of a server | 10 | `database_limit_reached` |
| Databases of a host | **setting** of the host | `database_host_full` |
| Connections open with one database's account | 50 | the database refuses it |
| Connections open to a managed host | 600 | the database refuses it |
| Name of a host | 190 characters | `name_too_long` |

A managed host also has 2 CPUs, 1.5 GiB for the temporary files of its queries and
512 MiB for those of one of them. What the databases of a host hold is
[not limited](INSTALL.md#security-notes): they share its disk.

## Schedules and backups

| What | Limit | Refused with |
|---|---|---|
| Schedules of a server | 50 | `schedule_limit_reached` |
| Tasks of a schedule | 25 | `tasks_too_many` |
| Name of a schedule | 190 characters | `name_too_long` |
| Cron expression | 256 characters | `cron_invalid` |
| Command of a task | 4096 characters | `task_command_too_long` |
| Backups a schedule keeps | 365 | `invalid_request` |
| Backups of a server waiting to run | 20 | `pending_backup_limit_reached` |
| `.quetzalignore` | 32 KiB, 256 patterns, 16 wildcards in one | the backup copies every file and says why |

A backup, a restore or an import has 4 GiB of memory and 4 CPUs for `restic`,
2 GiB and 2 CPUs for each step on a database, and 50 GiB for the dumps of a
server's databases together. One that needs more fails and names the limit.

## Notifications

| What | Limit | Refused with |
|---|---|---|
| Channels of a server | 20 | `channel_limit_reached` |
| Global channels | 100 | `channel_limit_reached` |
| Name of a channel | 190 characters | `name_too_long` |
| One setting of a channel | 4096 characters | `channel_setting_too_long` |
| Addresses checked against a server's members | 60 an hour for an account | `rate_limited` |

A server's channels more than 30 minutes behind skip to the present, and say so.

## Templates

| What | Limit | Refused with |
|---|---|---|
| A template | 2 MiB | `too_large` |
| One regular expression | 2048 bytes, 5000 steps written out | `template_pattern_too_large` |
| "Done" lines | 100 | `template_done_too_many` |

## Wake on connect and the proxy

| What | Limit |
|---|---|
| TCP connections through the proxy | 256; for one address, **setting** of the server |
| UDP flows through the proxy | 2048; for one address, **setting** of the server |
| Wakes one address may cause in an hour, over TCP | none; **setting** of the server, up to 60 |
| Pings answered for a sleeping Bedrock server | 20 a second for an address, 200 in all |

A full proxy lets a newcomer in at the expense of a connection the game is not
talking to, never of a player it is.

The limit of wakes counts the times a TCP connection from an address, or from an
IPv6 /64, did wake the server. Past it that address wakes nothing until its hour
is over; the others, and the panel's Start button, still do. A Minecraft player
of that address is told so when joining. Raise or remove the limit and the
addresses it held back are let in within five minutes. Set it only where
the server sees who connects (`preserveClientIP` in the API, or a node that keeps the
address): players behind one proxy, NAT or node share one count. It does nothing
for a game's UDP ports: the source of a datagram can be forged, and counting it
would let anyone lock a player out by writing their address.

## Requests

- A request has two minutes to arrive, and a file being sent may stop for as long.
- A connection left idle is closed after two minutes.
- What a remote cluster answers is read up to 64 MiB.
- An entry of the activity keeps 4000 characters of its text.
