# Security model and multi-tenancy

Longarm runs commands on other machines by design. This document describes
who may do what, how several people can share one hub and its workers
without seeing each other's work ("multi-tenancy level 2"), what is
isolated, what is not, and where the limits are. For reporting
vulnerabilities see [SECURITY.md](../SECURITY.md).

## Levels

| Level | Who shares the fleet | Isolation between people | How |
|---|---|---|---|
| 1 | one person (or people who fully trust each other) | none | the default: `[isolation] mode = "shared"`, every workload runs as the worker's service account |
| **2** | **semi-trusted users** (colleagues, a team, students) | **API ownership + one OS account per user on every worker** | users on the hub, `[isolation] mode = "per-user"` on Windows and Linux workers |
| 3 | untrusted users | per-job VMs / containers, network namespaces | not implemented (see [outlook](#level-3-outlook)) |

## Threat model (level 2)

**Actors.** Several people ("users") share one `longarm-hub` and its
workers. Each user has one or more devices; every device has its own client
certificate from the hub's CA, which names the user. **Admins** (admin
certificates, panel administrators) are trusted: they manage users, workers
and releases and may act on everything - except where a worker's owner
limits them locally ([worker-side access policy](#worker-side-access-policy)).
The hub operator and the machines' local administrators are trusted. Workers are trusted to enforce the rules
for the users they serve.

**Assets of a user A.** A's jobs and sessions (existence, command lines,
environment, state, exit codes, output logs, terminals), A's files, code
(mirrors, worktrees, uploads), secrets passed to A's jobs, A's dev servers
(ports), A's hub data (job index entries, events, devices, quota usage).

**Adversary.** User B - curious, not necessarily malicious, but able to use
every Longarm API with B's own certificate and to run arbitrary code as B on
every worker B can reach (that is what Longarm is for). B must not be able
to **read, modify, observe or interfere with** A's assets:

- through the Longarm APIs (worker gRPC, hub gRPC, hub web panel and its
  JSON/SSE API, MCP tools, `longarm daemon`'s local API, the built-in sshd);
- from inside B's own jobs, sessions and shells on a worker A also uses.

**Out of scope:** kernel, hypervisor and driver escapes; hardware and
timing side channels; denial of service beyond what quotas cover (disk
filling, network saturation, fork bombs inside B's own cgroup / Job Object);
compromised admins, hubs or workers; level 3 (untrusted code).

## Identities

- Every certificate carries an identity URI `longarm://<role>/<name>` and,
  for devices of a user, `?user=<user>` (`longarm://client/alice-laptop?user=alice`),
  plus the node's immutable ID (`urn:longarm:node:<uuid>`, see "Node
  identity").
  The **user** (the owner of everything a device creates) is the `user`
  parameter, or - certificates without one, e.g. from before
  multi-tenancy - the certificate's name.
- `longarm admin user add alice` creates the user on the hub and prints a
  join code **bound to the user**: the device that enrols with it gets a
  certificate of user `alice` (device name `alice`, or `alice-2`, ... or
  `--device`). Such a code enrols a user's **first** device only (`longarm
  admin user code alice` for a user added with `--no-code`): once a user has
  machines, the hub makes and accepts no more codes bound to the user -
  otherwise an admin could mint itself a certificate of the user. More
  devices come from the user's own sign-in: `longarm login` (Entra ID) or a
  pairing link the user approves in its panel login (`longarm panel-login`).
  The same holds for a panel login made by an admin (`user add --panel`, `user set --panel`):
  for a user without machines only. With users separated, client and admin
  codes always name their user (a device bound to no user would act as the
  user its name names), and an administrator's panel login never takes a
  user's name or login.
- On a hub without an identity provider, a client or admin device
  certificate can create its own Longarm user's panel login with
  `longarm panel-login` (`Fleet.PanelLogin`), or replace its password and
  TOTP with `--reset`, ending that login's panel sessions. This is the
  same trust level as minting an owned worker code (`Fleet.CreateWorkerCode`):
  possession of a device certificate lets its holder act as that user.
  The login is always role `user`, never admin, including when requested
  with an admin certificate. Workers, relays, certificates without a
  Longarm user, disabled users and identity-provider hubs are refused.
  Creation and reset are audited as `users/panel-login`, without secrets.
  Admin panel logins cannot be created or reset with a user's or worker
  owner's name; the reverse collision is refused too. Legacy admin
  logins with a user's name no longer act as that user in `/link` or in
  panel views: a name match is not a user binding.
- With Microsoft Entra ID sign-in, `longarm login` and the panel create
  the user on first sign-in and enroll the device without a code (see
  "Sign-in with Microsoft Entra ID").
- Teams are hub-side groups (`longarm admin team add t1 alice bob`). A job
  submitted with `longarm run --share team` (or `--share team:t1`) may be
  **read** (state, logs) by the members of the owner's team(s); only the
  owner and admins can kill it. Sessions are never shared.
- `longarm admin user disable alice` refuses the user's calls on the hub
  and - with the next policy push, within seconds - on every worker.
  `longarm admin user remove alice` revokes the certificates of all of
  alice's devices; with `--purge` every worker also kills alice's jobs and
  sessions and deletes alice's data and OS account.

## Node identity

Every node - worker, admin worker, client device, admin device, the holder
of a release certificate - has a unique, **immutable ID**: a random UUID
the hub assigns at enrollment (`internal/nodeid`). Its **name** is a
display name: it can change (`longarm worker rename`, `longarm admin
rename`, the panel) and, once the node is revoked, be used by a new node.
Authorization, revocation and the hub's records go by the ID.

**Certificates.** The identity URI SAN `longarm://<role>/<name>[?user=]`
stays (older binaries read it) and a second URI SAN carries the ID:
`urn:longarm:node:<uuid>`. CN and OU mirror name and role for humans;
workers keep the DNS SAN `<name>`. The name in a certificate is the
node's name when it was issued; the hub records it (`NodeInfo.cert_name`)
and clients dial a worker by it (TLS server name, longnet relay address)
while checking that the certificate carries the ID the hub reported - a
renamed node's certificate keeps working under its old name until the node
uses the one with its new name - then the older ones are **revoked** - and
no other node can answer for it. A client that resolved a worker to an ID
accepts only a certificate carrying that ID, or one without an ID whose
serial the hub reports for the node (`NodeInfo.legacy_serials`: issued
before node IDs, not yet renewed). Certificates issued before node IDs map
to their node only by **serial**: every certificate the hub issued or saw
is recorded with its node's ID (the migration's one-time mapping).
**Legacy compatibility never maps by name:** a certificate the hub never
saw, without an ID or with an unknown one, registers a new node only for a
name without any history (no node, revoked or renamed, ever had it; no
certificate was recorded for it) - otherwise it is refused, whatever node
now has the name; re-issue it for the node (`longarm admin issue --id <node
id>`; `longarm admin issue` gives a new node a fresh ID) or enroll again.
Certificates get the ID at their next renewal, including workers'
automatic renewal. `longarm-hub issue` (on the hub, also next to the running
hub: `longarm-hub-relay-cert`, `longarm-hub-release-cert`) issues like the
hub: for the non-revoked node of that name and role (its ID, the serial
recorded against it), else for a new node it creates in the database, which
the running hub takes over on that node's first call. It needs the hub's data
directory (the CA key), so whoever can run it could issue anything anyway.

**Names never collide with IDs.** Two rules make every target string mean
one thing:

1. Names are **unique among non-revoked nodes** - enforced by the hub's
   database (a unique index over the names of non-revoked nodes) and
   checked at enrollment, sign-in, pairing and rename. A renamed node's old
   name stays reserved while its certificate still has it. Revoked nodes
   keep their names as history; they don't block reuse.
2. A name never **looks like an ID**: names made only of hex digits and
   dashes, 4 characters or more (`^[0-9a-fA-F-]{4,}$`), anything that parses
   as a UUID, and the reserved `id:` / `name:` forms are refused. A name
   derived from a host name that would break the rule gets a prefix: `w-`
   for workers (`1234` -> `w-1234`), `d-` for devices (a user `cafe`'s
   device: `d-cafe`).

**Targets.** Wherever a node is named - `longarm run|exec|session start|
attach|get|put|tail|forward|...`, `longarm worker share|label|remove|
rename`, `longarm admin approve|revoke|drain|label|rename|profile assign`,
port links, the panel's actions, MCP tools - the target is resolved to an ID:

| Target | Means |
|---|---|
| `id:<prefix>` | the node whose ID starts with the prefix (dashes and case ignored) |
| `name:<name>` | the node with that exact name |
| a full UUID | that node |
| hex digits and dashes, 4+ characters | an ID prefix (git-style; never a name, rule 2) |
| anything else | a name |

A target resolves among the nodes the caller **may see** only ([What admins
see](#what-admins-see)): with multi-tenancy another user's private worker
or device is no candidate at all - by name, full ID, ID prefix or the
explicit forms it gets word for word the answer of an unknown target ("no
worker ..."), before anything is done or audited, and an ID prefix it
shares with a visible node is not ambiguous (an ambiguity lists visible
nodes only). Admins are no exception.

Among the nodes visible to the caller (others' own workers don't exist for
a user). A name means the non-revoked node of that name; with none, the one
revoked node of that name (dispatching to it fails: revoked). A prefix
needs at least 4 hex digits and must be unique: a prefix (or a name of
several revoked nodes) matching more than one node is an **error that
lists the candidates** - short ID, name, owner, state - and nothing is
ever guessed. With rules 1 and 2 a bare target is a name match or an
ID/prefix match, never both. On the client, `workers.toml` entries win for
names (as before), then the hub's list (or its cache).

**Output.** IDs appear next to names in their short form - the shortest
prefix that is unambiguous among the listed nodes, at least 8 characters
(`longarm ls`, `longarm worker ls`, `longarm admin nodes`, `longarm jobs`,
`longarm sessions`, the panel, the tray). JSON gains ID fields, additively:
`NodeInfo.id` / `cert_name` / `companion_id`, `FleetJob.worker_id`
(`jobs --json`), `workerId` (`sessions --json`), `PlaceUpdate.worker_id`,
`FleetEvent.node_id`, `PortLink.from_id` / `to_id`, `Whoami.id`,
`JoinResponse.id`, MCP `id` / `worker_id`.

**Revocation is by ID.** The revocation list workers get holds the revoked
certificates' serials (which covers certificates without an ID until they
expire) and the revoked nodes' IDs (any certificate carrying one is
refused, until the node's last certificate would have expired). Names are
never revoked: right after `longarm admin revoke box`, a new node may join
as `box` - with a new ID, which the old revocation doesn't touch - and
an unseen certificate of the old `box` is never mapped to it (see above).
For certificates **without** a node ID the list also carries **legacy name
revocations** (role and name): when a node whose history has ID-less
certificates is revoked, or renamed and adopts its new certificate, the
names of those certificates are listed, and any ID-less certificate with a
listed role and name is refused - by the hub and by every worker, in the TLS
handshake and on every call - so a copy the hub never saw stops working
too. Certificates with a node ID ignore that list: the name stays free for
new nodes.

**Renaming** (`longarm worker rename <worker> <new>` for owners, `longarm
admin rename <node> <new>` for admins, the panel's Rename) keeps the ID, so
jobs, shares, labels, port links and history stay with the node. It is
audited (`nodes/rename`). A worker that follows renames (longarmd with the
`node-id` capability) is asked at once to renew its certificate with the
new name, and restarts itself when a listener depends on the name (longnet);
older workers keep the old certificate name (clients reach them by it)
until they are updated. Once the node uses the certificate with its new
name, its older certificates are revoked (renewals before that, even with
an old certificate, keep this pending). A device acts as a **pinned
user**: one whose certificates named no user acts as the user of its name,
and that user is recorded at its registration (join, migration, first
use) and kept through renames - a renewal under a new name never makes it
another user; a device whose user can't be written into a certificate under
another name (not a valid user name) is not renamed (enroll it again).
Who may rename what: owners their own workers; admins (with multi-tenancy)
their own user's workers and devices and the fleet workers - another user's
machine is "not found" (above); without multi-tenancy admins rename any
user's machine. Relays and release credentials are never renamed (nodes
check their certificates' names). A rename never gives a node a Longarm
user's name (a live or purged user's: only that user's own devices may
carry it, never a worker) and never a name another non-revoked node has as
its name or certificate name; when that node is one the caller may not see,
the answer says only that the name is taken.

**Admin worker pairing.** A worker and the admin worker enrolled with it by
one pairing are linked by ID (`store.Node.Companion`, both ways; shown as
`NodeInfo.companion_id`, with `companion` / `machine` - the names - filled
from it), never by the `-admin` name suffix (names are reused); an admin
worker enrolled alone is linked to the owner's one worker on its host
without a companion (none or several: no link). The migration carries
pairs a hub recorded by name over by ID (both sides linking each other)
and links the remaining ones (an admin worker and the one worker of the
same owner on the same host). `longarm ls`, the tray and the panel pair by
the name suffix only for nodes from an older hub (no IDs). Others than the
owner never see the admin worker of a shared worker (`companion`,
`companion_id` cleared; events naming it redacted).

**End-to-end trust.** Endorsements bind the ID (see "End-to-end trust"):
an endorsement made for a node's request that carries its ID (v2) is one
signature over a message in its own domain (`longarm-endorsement-v2`) that
covers the ID - there is no name-only signature beside it, so removing the
ID (or adding one to an old endorsement) leaves nothing valid: **no
downgrade**. Peers hold a v2 endorsement to the certificate's ID - it stays
valid through renames and can't be moved to another node. Peers before
node IDs can't verify v2 endorsements and refuse them (fail closed): update
the peers before endorsing nodes with IDs. An endorsement made before node
IDs (v1) binds the **name**: valid for its node while the node's
certificate has that name (until a rename), and - on a certificate that
carries an ID - only if it was made before the end of the transition
window (`pki.LegacyEndorsementCutoff`, 2027-01-31); a node with an ID
refuses to install a v1 endorsement. Either way the endorsed thing is the
node key, and the certificate's TLS key is bound to it: a new node that
gets an old node's name (after a revocation) has another node key, so the
old node's endorsement doesn't verify for it - there is no window where it
inherits trust.

With `require_workers` a worker's endorsement is held to **what the user
asked for**: a worker targeted by name - typed, a `workers.toml` entry or an
ad-hoc `name@host:port` - must have been endorsed under that name (the hub
maps names to nodes, and end-to-end trust doesn't take its word for it: a
renamed worker needs a new endorsement, or a target by ID); one targeted by
ID or prefix must have an endorsement carrying a matching ID; an expected ID
must be the endorsed one. Only automatic placement, fleet-wide listings and
monitoring accept any worker the user's keys endorsed - explicitly, and a
placement only for the operation it was made for (by its job id): a later
request naming the placed worker is held to that name; a target without a
name or ID is refused otherwise. A device holding the user
key that endorsed it re-endorses itself under its ID after its first
renewal with an ID.

**Port links** bind their ends' IDs: the owner's signed consent names the
ends' node IDs (`PortLinkSpec.from_id` / `to_id`, resolved by the client
and - with `require_workers` - verified by dialing each end as the user
named it: what is signed is the identity that handshake authenticated,
and a hub listing another node for the end is refused), the hub's grant
carries them too, and each worker
holds both ends to them: the target accepts only a caller whose certificate
is the grant's `from_id` and only a grant whose `to_id` is its own; with
end-to-end trust each end's endorsement must be the owner's and for that ID.
A consent from an older longarm (no IDs) is held to the ends' **endorsed
names** - never the hub's labels: a hub that relabels another of the
owner's workers can't reuse a consent. (Worker-to-worker grants for other
purposes, e.g. hand-off, bind IDs the same way.)

**Migration** (hub database schema 5 -> 6, at the first start of a hub
with this version; one transaction with the schema version - a failure
leaves the schema-5 database as it was, and the next start migrates from
scratch; migration 5 is the audit attribution of [What admins
see](#what-admins-see), whose columns the records keep):

- every node gets an ID; names stay as display names; the nodes table is
  keyed by ID with the unique index over non-revoked names;
- every device's user is pinned (its user, else - the user it acted as -
  its name) before any rename;
- a name that breaks rule 2 is changed (`w-`/`d-` prefix, then `-2`,
  `-3`... if an active node has the result: names that stay are reserved
  first), with an audit record (`hub/migration`, `nodes/rename`) and a
  warning in the hub's log; a device whose pinned user (its old name) can't
  be carried in a certificate under the new name is revoked instead, with
  its certificates (enroll it again). Names with a letter beyond a-f
  (`alice-pc`, `e2e-worker`, `pc-x7k2-admin`) pass unchanged;
- certificates and audit records get their node's ID (by the old name, the
  old key); the job cache is re-keyed by worker ID; port links get
  `from_id` / `to_id`; admin worker pairs get their companion link;
- existing certificates keep working: the hub maps them by serial (the
  certificates it knows - never an unknown one by name), and they get the
  ID at their next renewal. Old clients and workers keep working: they send
  names, which the hub resolves; they ignore the new SAN (but can't verify
  v2 endorsements, see above).
- the migration's rename records are attributed to the machine's user (its
  owner sees them).

**Older versions** (tested with the released v0.1.21 and v0.1.13 binaries:
`e2e/compat_old_test.go`): workers and clients keep their certificates and
renew into ones with the node ID; old clients list the hub's nodes under the
names in their certificates (a client without `ListNodesRequest.node_ids`),
so a worker the migration renamed (an older longarmd keeps its
certificate's name: `dead` listed as `w-dead-2` to new clients) is reached
by old clients under its certificate's name; old and new nodes reach each
other directly and through the hub's and external relays (older
longarm-relay too: it enforces the revoked serials, this version's also the
revoked node IDs). With end-to-end trust, endorsements made by older nodes
(name-bound) are verified by new ones; ID-bound endorsements made by new
nodes are refused by older nodes - update the workers (and clients) that
verify them.

**Rollback**: a hub refuses a database a newer hub migrated ("database
schema 6 is newer than this longarm-hub"). Going back to the previous
release means restoring the database from before the upgrade (on Azure the
Litestream snapshot taken before the deploy), losing what changed since -
never running the older hub on the migrated database.

## When users are separated

The **hub** separates users as soon as one user exists (`longarm admin user
add`), a worker with per-user isolation has connected, a user-owned worker has joined, or `[tenancy]
enabled = true` is set in `hub.toml`. Until then everybody sees everything,
as in a one-person fleet (so a person with a laptop and a desktop as two
plain client certificates keeps seeing both machines' jobs).

The hub pushes a **tenancy policy** to every worker (users, teams, quotas,
disabled and purged users; persisted in `<data>/tenancy.json`). A worker
enforces ownership on its API when the policy says users are separated
**or** it runs with `[isolation] mode = "per-user"` **or** - for everybody
but the worker's owners - its `[access]` policy restricts anybody
([below](#worker-side-access-policy)).

## What is enforced

### Longarm APIs (hub and workers, default deny)

| Item | Owner | Team member (shared job) | Other user | Admin |
|---|---|---|---|---|
| jobs: get, list, logs, wait | yes | read-only | not found | yes |
| jobs: kill | yes | no | not found | yes |
| job ids | | | taken ids are refused (`AlreadyExists`, no details) | |
| sessions: list, attach, kill, logs | yes | no | not found / denied | yes (`--owner`) |
| files, workspace sync, exec, sshd/sftp | as the user's OS account (per-user) | - | - | as the admin's own account |
| port forwards (per-user) | to loopback ports the user's own processes listen on | - | refused | any loopback port (`[forward] targets = "any"`: any address) |
| port links (`longarm link`, `fleet_link`): create, list, remove, use | own (as the user's account on both workers, per-user), between workers the user may use; both workers' own policies apply ([below](#port-links)) | - | not found; can't use the listener (per-user) | like any user: lists its own user's links only (`link ls --all` too); removes any by id (own links: only between workers the admin's user may use) |
| worker metrics | aggregate (no process lists) | - | - | with process lists |
| hub job index, events, `longarm jobs`, MCP tools | own + team-shared | | hidden | like any user: own + team-shared ([below](#what-admins-see)) |
| hub node list (`ls`, `worker ls`, `admin nodes`, tray, panel "Nodes", events) | workers without process lists and others' mirrors; own devices | | others' devices hidden | like any user: own workers and devices, workers shared with the admin, fleet workers; everybody else's machines only as counts (`longarm admin summary`, panel "Fleet") |
| audit log, users, teams, join codes, link reports, releases, profiles | no | | no | yes - naming only machines the admin may see as a user; the audit log only with the records about the admin's own user, the rest counted ([below](#what-admins-see)) |
| web panel | "My jobs", nodes (read-only), "Me" for user logins | | | "Nodes" and "Jobs" as the admin's user, "Fleet" (counts), "People" (users, teams, quotas; device counts), the rest of the administration |
| a worker with `[access]` | users not in `users` get node info only | | | an admin certificate of a non-owner gets what `admins` allows (`own`: the "Owner" column; `observe`; `none`) |
| a user-owned worker (`longarm worker add`) | its owner; users it is shared with | | hidden on the hub, never placed, node info only on the worker | sees, shares, unshares and removes it on the hub; on the worker refused like anybody unless owner or shared with ([below](#user-owned-workers)) |

The "Admin" column is the default (`[access] admins = "full"`); a worker's
owner can narrow it on that worker, and the worker's owners always keep it.

Every worker audit record carries the acting certificate and, for devices
of a user, the user (`"user": "alice"`); the hub's records name the caller
(`web/<login>`, `admin/<name>`). A request the hub relays to a worker (panel
kill / logs / submit) is checked on the hub and audited on the worker as
`<who> via hub`; hub-submitted jobs run as the requesting user.

### Quotas

Per user (`longarm admin user add|set ... --max-jobs ...`) with a default in
`hub.toml` `[tenancy.default_quota]`:

| Quota | Enforced by |
|---|---|
| `max_jobs`, `max_mem_gb` (fleet-wide active jobs / reserved memory) | the hub's scheduler (`longarm run` placement, panel and `longarm admin run`): the request waits in the queue (or fails with `--no-queue`) |
| `max_jobs_per_worker`, `max_mem_gb_per_worker`, `max_sessions_per_worker` | every worker, on submit / session start |
| `job_mem_gb`, `max_job_mem_gb`, `job_cpus`, `max_job_cpus` (per-job defaults and caps) | every worker: Job Object memory / CPU-rate limits on Windows, cgroup `memory.max` / `cpu.max` on Linux (per-user isolation) |

### Per-user OS isolation on workers

`[isolation] mode = "per-user"` in `longarmd.toml` (MSI `ISOLATION=per-user`,
deb `LONGARM_ISOLATION=per-user` / `longarmd-peruser.service`, `longarmd
service install --isolation per-user`). longarmd runs as **LocalSystem**
(Windows) or **root** (Linux) and maps every Longarm user to a local account
`la-<user>` (prefix: `[isolation] account_prefix`; names that don't fit are
shortened with a hash), created on first use.

| | Windows | Linux |
|---|---|---|
| account | local user, random 40+ character password nobody knows; only "Log on as a batch job"; denied interactive, remote desktop, network and service logon | `useradd`: locked password, own group, private home (0700), no supplementary groups |
| how workloads start | S4U logon (`LsaLogonUser`, no password; needs SeTcbPrivilege) → primary token → `CreateProcessAsUser`, suspended until assigned to the job's Job Object; a window station of its own logon session; only its standard handles inherited | `setuid`/`setgid`, supplementary groups dropped, its own cgroup v2 (`/sys/fs/cgroup/longarm/<account>/<job>`, started inside it with `CLONE_INTO_CGROUP`), umask 077 |
| profile / home | `C:\Users\la-<user>`; longarmd keeps the profile loaded while it runs (HKCU for all the user's processes) | `/home/la-<user>` |
| who runs what as the user | jobs, sessions (ConPTY / pty), `exec`, the built-in sshd's shells, commands and **sftp**, and a short-lived **user helper** (`longarmd user-helper`) that does every Files and Workspace call, job preparation (git fetch, worktrees) and worktree pruning | same |
| what stays privileged | longarmd and the per-job **shims** (they start the workload as the user and write `status.json` / `out.log`; job directories are not writable by the user, so a user cannot make a privileged shim do anything else) | same |

**Data layout** (default `<data>/users`; `[isolation] users_dir`):

```
<data>/                     SYSTEM + Administrators / root only; users may only traverse it
  tls/ audit.log tenancy.json ...
  users/                    traverse only (no listing)
    la-alice/               SYSTEM + Administrators (+ traverse for la-alice) / root:la-alice 0710
      owner                 "alice"
      jobs/ sessions/       job and session dirs: privileged, private
      mirrors/ worktrees/   owned by la-alice, private (owner + SYSTEM + Administrators / 0700)
      staging/ tmp/
```

Mirrors are **per user**: alice's objects never land in a mirror bob's jobs
read. The scheduler's cache affinity is per user too (workers report
`<user>/<repo>`; other users don't see the repository names).

**Secrets** (`--secret-env`) are kept in the shim's memory (a privileged
process) and the job's environment (the user's processes). Other accounts
cannot read either (Windows: no `PROCESS_VM_READ` on other users' processes;
Linux: `/proc/<pid>/environ` needs ptrace access). On disk they exist
nowhere; logs are redacted. A job's **stdin payload** (`run --stdin-file`)
takes the same path - the submit's mTLS connection to the worker (the hub
never sees it; a longnet relay forwards only TLS records), longarmd's and
then the shim's memory, a pipe into the job - and is stored nowhere; job
records and the audit log carry its size only.
Unlike secrets it is not redacted from the job's output. A **forwarded git
credential** (`--git-auth forward`) takes that path too but stops at
longarmd: it never reaches the shim or the job
([forwarded git credentials](#forwarded-git-credentials)).

**Port forwards** (`longarm forward`, `fleet_forward`, ssh `-L`): only to
loopback ports on which a process of the caller's own account listens
(Windows: `GetExtendedTcpTable` → owning process → its token's user;
Linux: `/proc/net/tcp{,6}` → socket uid). A port with a listener of another
account is refused, too.

**The built-in sshd** (`longarm ssh-config`, `longarm proxy`): shells, `exec`
and sftp run as the caller's account; direct listeners with
`authorized_keys` are ignored in per-user mode (they have no Longarm
identity).

**Toolchain** (hub profiles) is installed machine-wide in per-user mode
(winget `--scope machine`, npm global packages next to `node.exe` on
Windows, `uv` in `/usr/local/bin` on Linux) so every account has git, node,
pnpm, uv, pwsh, claude and copilot; per-user agent settings (`~/.claude`,
`~/.copilot`) stay in each account's profile.

**macOS** workers refuse `mode = "per-user"` with a clear error (launchd +
setuid per user is not implemented); they stay usable in shared mode, with
API ownership only.

### Loopback between users (Linux)

Without help from the firewall, every local process can connect to every
loopback listener: bob's job could talk to alice's dev server on
`127.0.0.1:3000`. With `[isolation] loopback = "isolate"` (the default)
longarmd installs and owns the nftables table `inet longarm` that refuses
TCP connections between **different isolation accounts** over `lo`
(`127.0.0.0/8`, `::1` and the machine's own addresses, which are routed
via `lo` too):

```
table inet longarm {
	chain output {
		type filter hook output priority 0; policy accept;
		oif != "lo" return
		ct direction original ct mark and 0xffff0000 == 0xffff0000 tcp flags & (syn | ack) == syn reject with tcp reset
		ct state invalid tcp flags & (syn | ack) == syn | ack meta skuid { 1001, 1002 } counter drop
		ct state new jump sender
		ct direction original tcp flags & (syn | ack) == syn jump sender
		ct direction reply ct mark and 0xffff0000 != 0x00000000 tcp flags & (syn | ack) == syn | ack jump answer
		ct direction reply ct mark and 0xffff0000 != 0x00000000 meta l4proto udp jump answer
	}
	chain sender {                          # who opened the connection
		ct mark set ct mark and 0x0000ffff
		meta skuid 1001 ct mark set ct mark or 0x03e90000 return   # la-alice
		meta skuid 1002 ct mark set ct mark or 0x03ea0000 return   # la-bob
	}
	chain answer {                          # who answers it
		ct mark and 0xffff0000 == 0x03e90000 meta skuid 1001 return
		ct mark and 0xffff0000 == 0x03ea0000 meta skuid 1002 return
		meta skuid != { 1001, 1002 } return
		ct mark set ct mark or 0xffff0000 counter drop
	}
}
```

How it works: the first packet of a connection on `lo` records the sending
account (`meta skuid` of the socket) in bits 16-31 of the conntrack mark:
its tag, the low 16 bits of its uid (0 for root and every non-account uid).
The listener's answer - the SYN-ACK, which the kernel attributes to the
listening socket, SYN-cookie and retransmitted SYN-ACKs included - is
checked in the output hook: an answer from another account's socket (or
one without a full socket the rule can attribute, which is rare) is
dropped and the connection marked blocked; the client's retransmitted SYN
then gets a TCP reset, so `connect()` fails with "connection refused"
after about a second. UDP replies between accounts are dropped the same
way.

The tags depend on the uid alone, so replacing the table when accounts are
added or purged never re-labels running connections (a position in the
account list would: long-lived connections would then count as another
account's). Accounts with uids below 65535 - useradd's usual range - are
their own tag; two accounts whose uids agree in the low 16 bits (e.g. 1001
and 66537), or a uid ending in 0x0000 / 0xffff, cannot be told apart: the
rules are then refused like an `nft` failure (warning, or no start / no new
account with `loopback = "require"`) - give the account another uid.

- **Kept working**: connections within one account (IPv4 and IPv6),
  root's connections to the accounts' ports (Longarm's port forwards, ssh
  `direct-tcpip`), the accounts' connections to root and system services
  (DNS on `127.0.0.53`, databases, longarmd's local API), everything not
  on `lo`, and other uids among themselves. It is uid based, so jobs,
  sessions, `exec`, sftp and the user helper are covered alike, with or
  without cgroups.
- **Lifecycle**: longarmd replaces the table atomically (`nft -f`) at start
  and whenever an account is created or purged; it stays while longarmd is
  stopped or restarting (the jobs outlive longarmd); `longarmd leave
  --purge`, uninstalling (deb prerm; `longarmd service uninstall` of a
  per-user service) and `loopback = "allow"` remove it. A longarmd switched
  to shared mode by editing `longarmd.toml` leaves it (it cannot tell its
  old table from another per-user longarmd's): remove it by hand with `nft
  delete table inet longarm`. Only one per-user longarmd per machine (the
  table name is fixed).
- **Ordering**: at start the table is in place before any space's
  supervisor runs a job; a new account (or a re-created one) is added to
  the table before anything runs as it - with `loopback = "require"` a
  failure leaves the user without a space (their next call retries).
- **Failure**: without `nft` (package `nftables`), without root or when the
  kernel refuses the rules, longarmd logs a warning and runs on unprotected;
  `loopback = "require"` makes it refuse to start (and to create accounts)
  instead. `loopback = "allow"` turns it off.
- **Requirements**: nftables with conntrack on `lo` (the default; a
  `notrack` rule for `lo` disables the protection), kernel and nft from
  the last years (`ct mark`, `meta skuid`, `reject` in output: Linux 4.x,
  nft 0.9). The upper 16 bits of the conntrack mark of loopback
  connections belong to Longarm. The table turns connection tracking on
  if nothing else (ufw, Docker, firewalld) did - all traffic is then
  tracked; mind `nf_conntrack_max` on very busy hosts. An account's
  SYN-ACK that conntrack considers invalid (sender unknown) is dropped too.
- **Limits**: UDP between accounts is one-way deliverable: a datagram from
  bob's socket to a port alice's process bound on `lo` **arrives** (it
  opens the conntrack flow; the output hook sees only the sender's socket,
  and in the input path the receiving socket is generally not looked up
  yet, so no rule can match its uid); only alice's replies are dropped. So bob can send requests
  to alice's UDP services (DNS-like or "fire and forget" protocols act on
  them) but gets no answers; protect UDP listeners by authentication or
  bind them elsewhere. Unix sockets (filesystem: protect them with file
  permissions; abstract ones are reachable by everyone) are not covered;
  neither are raw protocols other than TCP and UDP. SYN-cookie SYN-ACKs
  carry the listening socket and are judged like others; answers the
  kernel sends without a full socket (rare) fail closed. With
  `net.ipv4.tcp_fastopen` server mode enabled (not the default) data in a
  Fast Open SYN reaches the listener before the answer is dropped. A
  connection is attributed to the uid that **created** the socket.

Evaluated and not used: per-job network namespaces (outbound networking
would need veth/NAT or slirp per job), the `socket cgroupv2` match on the
receiving side (only listeners inside a job's cgroup would be covered -
not sessions or the user helper - cgroup ids are resolved when the rule is
loaded, kernel 5.13+), cgroup `connect4/6` BPF programs (BPF loading in
Go, a large dependency) and `iptables -m owner` (sender only).

**Windows** has no equivalent (Windows Firewall does not filter loopback
traffic of ordinary processes): the gap below stays there.

## Worker-side access policy

The owner of a worker machine limits, **on the worker**, what the hub's
admins and users may do there. The policy is `[access]` in
`<data>/longarmd.toml` - nothing the hub sends (tenancy policy, profiles,
commands) can change it:

```toml
[access]
users  = ["alice", "bob"]   # who may use this worker (default: everybody the hub admits)
owners = ["alice"]          # always full rights for their role; users implicitly
admins = "own"              # other admin certificates: full (default) | own | observe | none
hub_job_details = false     # default true
```

| Caller (its user = the certificate's `user`, else its name) | Gets |
|---|---|
| user not in `users` ∪ `owners` (when `users` is set) | `Node.Info` only; everything else `PermissionDenied`, audited with the reason |
| an owner | today's rights for its role: an owner's admin certificate is a full admin, an owner's client certificates act on everything when the hub does not separate users |
| admin certificate of a non-owner, `admins = "full"` | everything (as without `[access]`) |
| ... `admins = "own"` | what a client certificate of its user gets: its own jobs and sessions, no `Admin.Gc` / `Admin.Shutdown`, no process lists, no attaching to or killing others' sessions and jobs, port forwards as for any user |
| ... `admins = "observe"` | `Node.Info`, `Metrics.Snapshot` / `Metrics.Stream` without process lists |
| ... `admins = "none"` | `Node.Info` |
| client certificates | unchanged (subject to `users` and ownership) |

- A restricting policy (`users` or `owners` set, or `admins` other than
  `full`) turns on **ownership checks** on the worker even when the hub
  does not separate users - otherwise in a one-person fleet everybody
  acts as an admin. The owners are exempt: their devices keep seeing and
  controlling each other's jobs and sessions as before (with plain
  certificates without a user, list the certificate names as owners).
  Per-worker quotas still come only from the hub's tenancy policy.
- The **hub session**: with `users` set or `admins` other than `full`,
  `[hub] remote_jobs` defaults to `none` (the panel's and `longarm admin`'s
  kill / logs / run through the hub are refused); an explicit value in the
  file wins. Jobs the hub submits (`remote_jobs = "all"`) must still be for
  a user in `users`.
- `hub_job_details = false`: the job reports, the audit lines forwarded to
  the hub and the metrics the worker sends to the hub carry no command
  lines, environment (names), working directories, workspace repositories,
  file paths, ssh commands, forward targets, error texts or process lists.
  The hub keeps job id, owner, submitter, sharing, state, times, exit code
  and resources (a `type` label replaces the command for the scheduler's
  sizing of claude / copilot jobs), so scheduling, quotas and the panel's
  job list keep working. Repository names in the worker's mirror list (the
  scheduler's cache affinity) are still reported. The local `audit.log`
  keeps the full records. Port links: the link states the worker reports
  (`longarm link ls`) keep state, path kind and counters but no error
  texts (they quote addresses) and no endpoint; their audit lines keep the
  link id and owner - the hub created the link and knows its ends and
  port, so nothing about a link's target is new to it.
- longarmd refuses to start with an unknown `admins` value or an invalid
  user name, and logs the effective policy once at start
  (`access policy policy="users=... owners=... admins=..." remote_jobs=... hub_job_details=...`).

**What it protects against**: hub admins acting with their admin
certificates (directly or through clients and MCP tools) and through the
hub session (web panel, `longarm admin kill|logs|run`), and hub-side
visibility of what the worker's users run.

**What it does not protect against**:

- **Names are the hub's word.** `owners` and `users` match the user a
  certificate names, and the hub decides that: any hub admin can enroll a
  device as an owner (`longarm admin join-code --role admin --user alice`
  - no CA key needed), and whoever holds the CA key can mint one. The worker
  can't tell such a certificate from alice's own. Against insiders the
  policy only holds together with [end-to-end
  trust](#end-to-end-trust-the-hub-is-not-trusted-with-access) (owners'
  certificates endorsed by keys pinned on the worker); without it, it stops admins who
  use their own certificates and the hub session, nothing more. longarmd
  warns at start when `owners` / `users` are set without it.
- **Local administrators** of the worker machine (they can edit
  `longarmd.toml` and read everything).
- **Shared isolation**: `admins = "own"` makes an admin an ordinary user,
  and in shared mode ordinary users' `exec`, files and sshd run as the
  service account, which can read other users' worktrees and logs. Use
  per-user isolation, or `observe` / `none`.
- Jobs and sessions started before a policy change keep running; the
  policy is read at start (change it, restart longarmd).

## User-owned workers

A user can register their own machine as a worker (`longarm worker add`,
[usage](usage.md#your-own-workers)). The worker code names the user as the
worker's **owner**; the worker joins approved and is usable by its owner
only. In the first rollout of #173,
**new shares are refused**, including user/team additions and enabling everyone,
regardless of `can_share`; existing shares remain effective and their owner can
remove them without that permission. An admin never shares another user's worker.
Existing workers without an owner remain fleet workers; admins label, drain and
remove those. New worker codes and host-issued bundles require an existing
owner when users exist. Admin API codes default to the caller's own user and
refuse another owner; host operators can explicitly choose the owner.
An owned worker turns user
separation on (like the first user). A worker's name is never a user: a
worker certificate acts as no user on the hub (whatever its name), and no
machine may be named after a user other than that user's own devices
(enrollment refuses it).

| Caller (its user) | On a user-owned worker |
|---|---|
| the owner | everything its role allows, as on any worker |
| a user it is shared with (by name, a team of theirs, or everyone) | like any user of a multi-user worker: its own jobs and sessions only |
| anybody else, **admin certificates included** | hub: the worker is hidden (lists, events, history, panel, rollouts) and never placed for them, a named submit is "not found"; worker: `Node.Info` only, everything else (`Admin.Shutdown` / `Gc` too) `PermissionDenied`, audited as `worker owner/shares` |
| hub admins (the hub's API, panel) | count it (`longarm admin summary`), nothing else: share, label, drain, revoke, remove and every other operation **by name** answer "not found" exactly as for an unknown name, and do nothing. An admin takes a user's machines away by disabling or removing the user (`longarm admin user set <u> --disabled`, `admin user remove`) |

Admin certificates shared with get no admin rights over the owner's jobs
and sessions there. Every code, join, share, unshare and removal is audited
on the hub (`workers/code`, `workers/join`, `workers/share`, `workers/remove`);
the worker audits every change it receives (`worker/access`).

**Enforced twice, decided once.** The hub applies the rule when it lists
and places, and pushes owner and shares to the worker
(`HubCommand.worker_access` at every connect and change; kept in
`<data>/worker-access.json` across restarts and hub outages). Every owner push
also persists the fallback owner in `hub.toml`. The owner
holds from enrollment on: `longarmd join` writes it (and remembers the owned
code in the data dir's `hub.toml`), so a worker started before it ever
reached the hub - or without its file - serves its owner only; an
unreadable file refuses everybody until the hub sends the rule again. Pushes
carry a version: a late, older push never undoes a newer unshare. The
worker refuses everybody else on every call, and closes the connections -
with their sessions, forwards, ssh and log streams - of users who lose
access, whether by an unshare or by leaving a team the worker is shared
with. Followed log streams through the hub are re-checked on every poll.
`longarm worker claim` makes a visible ownerless, non-revoked, non-admin worker
the caller's own without changing its node ID. It cuts other users' connections
and port links and is audited as `workers/claim`; offline workers receive the
access rule on reconnect. Nothing automatically claims existing fleet workers.

For hubs without users, the host operator can run `longarm-hub adopt --user
alice [--map device-or-worker=bob]...`. This one-time, audited (`workers/adopt`)
plan creates tenants, pins non-revoked client/admin devices and claims ownerless
non-admin workers under the running hub's lock (or when it next starts).
The pinned device record wins over its old certificate **on the hub**; direct
worker access changes only after renewal issues a certificate with the pinned
user. Renew devices before using claimed workers. Existing jobs retain their
original owners. See [adoption and claiming](usage.md#your-own-workers).

Disabling or removing a user drops the user's unused worker codes; a code
whose owner is no longer a user does not join. But the worker's copy **comes from the hub**:
whoever controls the hub (its admins, its database, the CA key) can change
the owner or the shares, or enroll a device under the owner's name. The
pushed rule is applied strictly as an **extra deny after** the worker's own
`[access]` policy and end-to-end trust: it can never grant what those deny,
the hub has no way to write `longarmd.toml` or `trust/trust.toml`, and it
does not widen `[hub] remote_jobs` (jobs the hub submits must be for a user
the worker serves). **The hub session** is no way around it either: the hub
relays kill, logs and submit (panel, `longarm admin kill|logs|run`) to a
user-owned worker only for a caller whose user may use it - admins
included; others get `PermissionDenied` (audited as `workers/denied`). The
owner's own panel login acts as the owner and keeps working (with
`remote_jobs = "control"`, the default without `[access] users` or trust;
the worker's `remote_jobs` still applies on top).

**Against hub insiders** pin it on the machine, as `longarmd join` suggests:
`[access] users = ["alice"]` and `owners = ["alice"]` (plus whom alice shares
with), and [end-to-end trust](#end-to-end-trust-the-hub-is-not-trusted-with-access)
(`longarmd trust add-user <alice's key>`), so only devices alice endorsed get
in. With trust on, **sharing needs the worker's owner too**: a worker shared
with bob on the hub still refuses bob's devices until bob's user key is in
that worker's `trust.toml` (`longarmd trust add-user <bob's key>`), and bob
in `[access] users` if alice pinned it.
## Admin worker (Windows)

An **admin worker** is a second worker on the same machine that runs
commands with administrator rights: on Windows a `longarmd` running as
**LocalSystem** (the MSI's `ADMIN_WORKER=1`), so its owner can install
software and administer the machine remotely, also while nobody is signed
in. It is enrolled only through a pairing (`/link`) that carries its CSR
(`StartLinkRequest.admin_worker_csr_pem`, or kind `admin` alone) - with the
owner's Microsoft sign-in and approval; az sign-ins and join codes can't
make one. Its private key never leaves the LocalSystem longarmd: the
signed-in user's tray sends a CSR that longarmd made and hands the
certificate back. The `/link` page says, in a warning box, that the
pairing includes an **administrator** worker running commands as SYSTEM on
that machine, with its name (default `<worker>-admin`).

The hub marks it (`store.Node.Admin`, shown as the label
`longarm.io/admin=true`, `NodeInfo.admin_worker`) and enforces, whatever
the panel or the CLI does:

| Rule | Where |
|---|---|
| **Owner only, never shared**: `worker share` is refused for it (owner, `can_share` or admin alike); shares that reached its record anyway are ignored (`mayUse`), and the worker gets an access rule with the owner alone | hub (`ShareWorker`, `mayUseLocked`, `worker_access`) and the worker (owner/shares rule) |
| **Admin certificates get nothing**: a fleet admin who is not the owner is refused like any other user - hidden from users, `PermissionDenied` on the worker (owner-only means owner-only), and `--owner` (acting on another user's sessions) can't reach it either. Fleet admins count it (`longarm admin summary`) and can drain and remove (revoke) it by name | worker (`ownerDeny`), hub (`relayCheck`) |
| **No hub-relayed commands**: the hub relays no submit, kill or logs to it, not even its owner's (panel, `longarm admin run|kill|logs`): commands go to it directly with the owner's certificate (`workers/denied` in the hub's audit) | hub (`relayCheck`) |
| **Never placed**: no `auto`, `--require` (even `--require longarm.io/admin=true`), scheduler queue, `session start auto`, MCP or client-side pick chooses it (`sched.Pick` rejects it as "admin worker (by name only)"): it is reachable by its name only | `sched.Pick` (hub and client) |
| **Reserved label**: `longarm.io/...` keys are the hub's - `worker label`, `admin label`, join codes and sign-in labels can't set or remove them (`PermissionDenied`), and a worker's own `[hub] labels` with such keys are dropped | hub (`SetLabels`, `CreateJoinCode`, `StartLink`, hello) |

End-to-end trust applies as for every owned worker (pin the owner on the
machine: `[access] users/owners`, `longarmd trust add-user`), and every
exec, run, session, file put/get and tail on it is in the worker's audit
log as on any worker. The session worker of the same machine is an
independent node: it has no way into the admin worker's local API (a
LocalSystem-only channel) and gets no rights over it.

**On the machine** (the MSI, `install-helper admin-setup`): the admin
worker is the service `longarmd-admin` (LocalSystem; no password, so it
works on Entra-only machines) with its own data dir
`C:\ProgramData\Longarm\longarmd-admin` (SYSTEM and Administrators only)
and its own listener (127.0.0.1:7702). While it waits for its sign-in it
makes its key and CSR itself and leaves only the CSR in the hand-off dir
`C:\ProgramData\Longarm\admin-signin`, whose ACL is SYSTEM, Administrators
and the installing user (who is an administrator anyway: no other local
user can pair it as theirs or hand it a certificate). The tray adds the CSR
to the user's pairing and puts the approved enrollment back there; the
service installs it only if the certificate is for its own key, chains to
the hub's CA (the pinned one, when the hub was pinned) and carries
`longarm.io/admin=true` (an older hub's plain worker certificate is
refused), and then writes `[access] users = ["<owner>"]`, `owners =
["<owner>"]`, `admins = "none"` into its `longarmd.toml` - owner only on
the worker too, whatever the hub says later. It can be removed without
reinstalling: the tray's "Disable admin worker" (or `longarmd admin-worker
disable`, elevated) makes it leave the hub (its certificate is revoked),
removes its service and data, and records `AdminWorker=0` so upgrades keep
it off; uninstalling the MSI or upgrading with `ADMIN_WORKER=0` does the
same.

**Corporate-managed devices**: a LocalSystem service that runs remote
commands is what endpoint protection watches for. Microsoft Defender for
Endpoint, Intune compliance or attack-surface-reduction rules may flag,
block or report it; check with whoever manages the device before turning
it on, and expect the commands it runs to be attributed to SYSTEM in their
logs.

## Update service (Windows)

Every MSI install has **Longarm Update** (`LongarmUpdate`,
`longarm-update.exe`; `internal/updatesvc`): a LocalSystem service run from
the protected install dir. A SYSTEM process that installs software is a
target, so its only capability is installing a **Longarm MSI that is**

| Check | How |
|---|---|
| **from the recorded hub** | the hub in `HKLM\Software\Longarm` (`Hub`, written by the elevated installer helper: administrators only). No request names a hub, URL, file or key: the pipe protocol has no such field and refuses unknown fields. Downloads are HTTPS (system roots, same-host redirects only) from `GET /releases/latest.json`, `/releases/<v>/release.json` and `/releases/<v>/<file>` |
| **signed** | minisign signature verified against the release key **built into** `longarm-update.exe` (`-X .../update.PublicKey`; a build without one installs nothing), the trusted comment naming exactly `longarm-windows-<arch>.msi` and that version: an older release's signature can't be replayed, another file's (another architecture's MSI) can't be swapped in |
| **matching the hub's record** | size and sha256 of the release record, before the signature (`update.VerifyPackage`; the tray's own update banner checks the same, `verifyMSI`) |
| **strictly newer** | `update.CheckNewer`: a downgrade is refused, the installed version again is "up to date" - a reinstall only for an elevated local administrator (`--reinstall`), never over the network |
| **for this machine** | the MSI of the service binary's architecture only |

**Installing.** Downloads go to `C:\ProgramData\Longarm\updates\<version>\`:
`ProgramData\Longarm` must be owned and writable by SYSTEM /
Administrators only (`TrustedSystemPath`), `updates` gets a protected
SYSTEM-only DACL (whatever else is there - a junction, a file, a directory
with other ACEs - is removed, a reparse point itself and never its target,
and made anew), the package file is created exclusively, then opened with
read sharing only (no one can write, rename or delete it; a reparse point
or a hard-linked file is refused) and verified through that handle, which
stays open while the installer reads it. `msiexec /i <msi> /qn /norestart
/l*v <log>` runs from a one-shot scheduled task as SYSTEM
(`LongarmUpdate-Install`, created by the service, run on demand only), so
it is no child of the service: the MSI stops LongarmUpdate (`ServiceControl`,
and the upgrade helper records and restarts it), replaces its binary and
starts the new one, which reads the outcome from the installer's log and
the version it runs. A second action of the task starts the service again
in case an install failed before it could. One install at a time; the
directory is removed afterwards. Its log is
`C:\ProgramData\Longarm\updates\longarm-update.log` (SYSTEM only).

**Watchdog.** When an install starts, the service records which worker
services run (`longarmd-admin`, a `RUN=service` longarmd; not itself).
Two minutes after msiexec ended - its exit code read from the log; never
after a timeout, when it may still run - it starts those of them that are
stopped (the installer or its rollback left them so), up to three times,
and adds what it did to the result (`recovered`, `recover_error`). A
service that was stopped before the install stays stopped; nothing is
rolled back and no installer is touched; a newer install stops it.
User-session workers are not services: their host restarts them.

**Reporting to the hub.** The service's status (an install in progress,
its phase and download progress, who started it, the last result with its
code) is read by the machine's longarmd, which reports it over its own
hub session (`NodeReport.update`); the hub shows it as `NodeInfo.update`
to whoever may see the worker. Nothing in the service changes for this:
no request carries a hub, user or version beyond the existing install
request, and the status is read-only. The hub accepts update reports only
from the node's own current session, and creates "requested" states only
for its own rollouts; no client can set or clear a node's update state.
Users who are not the worker's owner (shared and fleet workers) see the
state, phase and a short code, not the worker's error text or message
(paths, hub addresses), nor the admin worker's name.

**The local API** is the named pipe `\\.\pipe\LongarmUpdate`: created as
the pipe's first instance (go-winio's `FILE_CREATE`, the NT form of
`FILE_FLAG_FIRST_PIPE_INSTANCE`: if another program holds the name, the
service fails to start rather than share it), remote clients rejected,
network logons denied, authenticated local users may read and write but
not add a server instance (`0x12019b`: no `FILE_CREATE_PIPE_INSTANCE`).
Clients connect at identification level and **verify the server** before
sending anything, without opening the server's process (a LocalSystem
process can't be opened by a user: the tray and a user-session longarmd
are users): the pipe instance's owner must be SYSTEM or Administrators (the
service's default owner; a user's process can't give what it creates
either owner), and the process that created the instance
(`GetNamedPipeServerProcessId`) must be the service's current process as
the service manager reports it (`QueryServiceStatusEx`), with the service
configured to run `longarm-update.exe` from the install dir the MSI
recorded (checked to be writable by administrators only) as LocalSystem
(`QueryServiceConfig`) - both readable with `SERVICE_QUERY_STATUS` /
`SERVICE_QUERY_CONFIG`, which interactive users have. Only administrators
can install or change a service, so a squatter (another process, or the
name taken while the service is stopped) gets `ErrImpostor` (tested). The
service identifies each client from its token
(`ImpersonateNamedPipeClient`, on a locked thread, reverted at once).

| Request | Who |
|---|---|
| status (installed, available, in progress, last result, auto) | any local user |
| install version X / the latest stable | any local user - harmless: only newer, signed releases from the recorded hub install. Rate limited (per caller, and installs for everybody together) and serialized ("busy") |
| reinstall the installed version | an elevated administrator |
| automatic updates on / off | the machine's owner (`SessionUserSID`, the user the MSI was installed for) or an administrator (SYSTEM too: the admin worker, itself owner-only) |
| "a job runs" (auto-update waits for a quiet moment) | any local user; it can only delay automatic updates, by a day at most |

**Remote updates** (`longarm worker update`, the tray's "Update to X") go
end to end to the worker - `MachineUpdate` on its gRPC port, mutual TLS
with end-to-end trust like every call - and only a certificate of the
**worker's owner** passes (the owner of a user-owned worker, an owner
pinned in `[access] owners`): other users, fleet admins' certificates
(owner-only means owner-only), worker certificates and fleet workers (no
owner) are refused. The worker passes the request to the service as the
user it runs as. **The hub can't trigger it**: none of its commands
(`HubCommand`) carries a machine update or an auto-update setting - a test
lists them, a new one must be reviewed - nothing in the hub package talks
to the service, and only `internal/longarmd/machineupdate.go`, behind that
owner check, sends it install or set-auto requests (tested). Rollouts
(`longarm admin release push`) still update self-updating workers, never
the admin worker, and can't make the service install anything. Automatic
updates are off by default and the hub has no way to turn them on: the
setting is in `HKLM\Software\Longarm\Update`, written by the service for
the owner or an administrator only.

What it does not protect against: an administrator of the machine (who
can replace the service anyway), a compromised release key (the key is
the trust anchor; rotate it with a new build), and a hub that withholds
releases (updates are then simply not offered). Like any owned worker,
the owner check rests on the names the hub's CA vouches for: pin the
owner's keys with end-to-end trust (below) so that a hub admin can't
enroll a device under the owner's name. Even then such a request could
only install a newer, signed Longarm release.

## Installer (Windows MSI)

The MSI is per-machine: its custom actions run elevated, as SYSTEM, with
values from MSI properties - and Windows lets a non-administrator run a
**repair** of a per-machine product elevated, with public properties of
their choosing. So the installer treats every property as untrusted input:

- **Values are data, never options.** Windows Installer formats properties
  into a custom action's command line unquoted. Every `longarmd
  install-helper` action passes `install-helper msi <step>
  #LONGARM-MSI#key=[PROPERTY]|key=[PROPERTY]...`; the helper takes the text
  after the first marker verbatim from the raw command line and parses it
  strictly (`longarmd.MSIData`): exactly the step's keys, each once (the
  template has them all, so an injected `|key=...` is a duplicate), each
  value against its own pattern - HUB is a host name with an optional
  port, SESSION_SID a SID of an existing user account, LABELS / LISTEN /
  JOIN_CODE / CA_FINGERPRINT / NODE_NAME their formats, no quotes, spaces
  or separators. `HUB='x" --exe "C:\...\evil.exe" --hub "x'` is refused,
  not parsed. CI (`TestMSICustomActionData`, `msi-check.ps1`) checks that
  every action passes exactly the keys its step expects.
- **No property names a program.** The helper runs, and registers as
  services and scheduled tasks, only the binaries next to itself, and
  first checks that their directory (and the files) can be changed by
  SYSTEM, Administrators and TrustedInstaller only (Program Files); an
  install directory a user can write is refused. The admin worker's service
  name and directories are fixed; a service data dir (`DATADIR`) must be
  below `%ProgramData%\Longarm`. The helper's log is
  `%ProgramData%\Longarm\install-helper.log` (that dir secured first, an
  old log replaced, never followed), not a user's temp dir.
- **Who asked.** The actions get `UserSID` - the account that started the
  install, a private property the command line can't set - and check its
  membership in the local Administrators group (directly, as Entra
  accounts on a Dev Box, or through domain groups; LocalSystem for
  deployment tools): a **repair or change** of the installed product is
  refused for non-administrators before anything else runs (the
  `LongarmdCheck` action right after `InstallInitialize`, so nothing is
  written - conditioned on the Settings component's action state, not on
  the public REMOVE property, so `REMOVE=ALL REINSTALL=ALL` doesn't skip
  it; only a real uninstall does); the service worker and the admin worker need an administrator
  (and the admin worker's sign-in hand-off goes to that administrator
  only); the user-session task and the tray's start are for the requesting
  user - another user's only for an administrator. (`AdminUser` /
  `Privileged` aren't used: under UAC they don't tell an administrator from
  a user an elevated repair runs for.)
- **The sign-in defaults** (Hub, CaFingerprint, Login, Labels, Mode in
  `HKLM\Software\Longarm`: where sign-ins without a hub go and which CA
  they pin) are written by the helper, not the MSI's Registry table: values
  validated, and a change of recorded ones only for an administrator
  (`ApplyMSISettings`) - a second layer behind `LongarmdCheck`.
- **Role changes from the tray** (`longarmd install-helper roles
  #LONGARM-MSI#client=1|worker=1|admin=|sid=S-...`, started elevated by the
  tray's Account tab through UAC) follow the same rules: the data is parsed
  by `MSIData` (each key once, `1` or empty, a SID); who asks is the
  process's own token, which must be an elevated administrator; the
  user-session task is the given (existing) user's, binaries only from the
  helper's protected directory; the admin worker needs the worker role, an
  administrator to sign it in, and takes its hub and CA pin from what the
  installer recorded in HKLM (never from the command line). It changes the
  task / service and the installer's record (Roles, SessionUserSID,
  AdminWorker) together, so uninstall still removes all of it; its result
  goes to `HKLM\Software\Longarm\RolesResult` (readable by the tray, not
  writable by users).
- **The upgrade helper** (`longarm-msihelper`, internal/msiupgrade: stops
  Longarm's processes before an upgrade or uninstall replaces their files,
  docs/usage.md "Upgrading with Longarm running") is the one elevated
  action not run from the install dir: it must run before the installed
  files are replaced, and an older installed longarmd doesn't know it, so it
  comes from the MSI's Binary table (extracted by Windows Installer into its
  own protected location; part of the signed MSI). Its only value is
  `UserSID` (`#LONGARM-MSI#usersid=[UserSID]`, parsed as strictly); the
  install dir is the one recorded in `HKLM\Software\Longarm\InstallDir`
  and must pass the same administrators-only check. It stops services by
  their fixed names (`longarmd-admin`, the recorded `ServiceName`), asks
  processes to stop through per-process events only their user, SYSTEM and
  Administrators may set (a pre-created, squatted name is refused by the
  process, which is then ended instead of asked), and ends by process id
  only processes whose image is directly in the install dir, re-checked
  against their start time and image path on the handle it terminates.
  For a non-administrator (an elevated repair) it stops only that user's own
  processes and nothing else. What it stopped goes to
  `%ProgramData%\Longarm\msi-upgrade.json` (that dir secured; SIDs and
  service names validated when read back; moved-aside binaries only between
  `<install dir>\<binary>` and `<install dir>\old`); the restart step
  (`install-helper msi restart`, the new installed longarmd) starts the
  recorded tasks and trays only for that user unless an administrator asked.
- **Task definitions** are XML built with `encoding/xml` from a SID checked
  against its pattern and the account database; the program is the
  installed tray / longarmd.
- **Planted data dirs.** Any user may create directories in ProgramData. A
  machine-wide data dir that exists before the install is kept only when
  the installer recorded creating it (`HKLM\Software\Longarm\Provenance`,
  written by the helper as SYSTEM - not one of the MSI's own values, which
  a repair rewrites from properties) and nobody but SYSTEM /
  Administrators (and the service's own account) can write it; otherwise
  it is moved aside and removed (reparse points removed, never followed)
  and created fresh with a protected ACL before anything is written. Older
  installs' service data dirs pass when they are protected. The admin
  worker's dir needs the record; its sign-in hand-off dir starts empty at
  every setup.
- **The admin worker serves only what its sign-in made.** It pins the hub's
  CA itself (`https://<hub>/ca.crt`, checked with the system's roots, or
  the given fingerprint) before it hands out its CSR; it installs only a
  certificate for its own key, from that CA, marked `longarm.io/admin=true`;
  it records that CA in the provenance key; at every start it refuses to
  serve when `tls/ca.crt` isn't the recorded CA (planted credentials have no
  record).
- **The hub can't make it act.** The admin worker ignores what the hub
  starts by itself - desired toolchains (package operations), update pushes
  (it updates with the MSI only: its self-updater is off), port links,
  relayed job requests (submit, kill, logs, toolchain apply) and data
  purges - and the hub refuses toolchain profiles for it, skips it in
  profile and release rollouts and never offers it a version. Revocations,
  its access list and drains (which only narrow) and the tailnet transport
  still apply.
- **Local surface.** Its listener (127.0.0.1:7702) is TLS 1.3 with a
  client certificate required and verified against the recorded hub CA;
  owner-only `[access]` on top. Its local control API is a named pipe whose
  ACL is SYSTEM only (the service's account); its data dir is SYSTEM and
  Administrators only; the hand-off dir is SYSTEM, Administrators and the
  installing administrator. It has no other endpoint (no health or metrics
  port). A user who creates the pipe's name first can only keep the local
  API from starting (a denial of service, logged).

## Port links

Port links (`longarm link`, [usage](usage.md#port-links-worker-to-worker))
let a user's processes on worker A reach a loopback port of worker B. They
are, with the owner's own transfers (a handoff's commits, `longarm cp`:
[below](#worker-to-worker-copies)), the only way one worker talks to
another; workers get **no control rights** on each other.

**How a link is authorized.**

1. A user (or admin) creates it on the hub; the owner is the caller. The
   hub checks that both are approved workers, the `--job` (if any) is the
   caller's and running, the quota (`[links] max_per_user`) and that the
   listen port is free on A; it stores the link and audits it.
2. The hub signs a **grant** - link id, owner, A, B, target port, listen
   port, expiry - with the private key of its hub certificate and attaches
   that certificate. The hub certificate is issued by the fleet CA, which
   every worker already trusts, so workers verify grants without any new
   key distribution.
3. The hub pushes every worker the **full list** of links naming it on the
   worker's own hub session (no new RPC for workers on the hub). The list
   is authoritative: a link that is not in it is revoked.
4. For each accepted local connection A calls `LinkTunnel.Dial` on B with
   its worker certificate and the grant. Besides the reads of an owner's
   transfer offers ([below](#worker-to-worker-copies)) this is the **only**
   RPC a worker certificate may call on a worker. B accepts it only if the grant's
   signature chains to the fleet CA with the `hub` role, the grant names
   the calling worker (mTLS identity) as A and B itself as the target, it
   has not expired, and the link is still in B's list with the same owner,
   source and port. B then applies `Forward.Open`'s checks for the owner -
   `[forward] targets`, and with per-user isolation: a process of the
   owner's account (and nobody else's) listens on the port - and connects
   to `127.0.0.1:<port>`. Every acceptance and refusal is in B's audit log
   (forwarded to the hub).
5. On A, with per-user isolation, longarmd accepts a connection to the
   listener only from a process of the owner's account (Linux: the uid of
   the client socket in `/proc/net/tcp{,6}`; Windows: the owning process of
   the client socket (`GetExtendedTcpTable`) and its token's user). macOS
   workers have no per-user isolation; in shared isolation any local
   process may use the listener. The listener binds both 127.0.0.1 and ::1, and
   jobs only get the link's variables while it is bound, so another
   account can't catch the owner's traffic on a free twin port. With
   users separated, only admins may link a shared-isolation source to a
   per-user target; the hub re-checks this whenever separation or a
   worker's isolation changes (and at start) and removes links no longer
   allowed.

**Revocation.** Removing a link (or its TTL, its job ending, its owner being
removed, either worker being revoked) pushes new lists to both workers;
both close the listener and cut every open connection through it, and the
hub stops relaying between the two workers when no link remains. Workers
also expire links themselves, so a link ends at its TTL even when the hub
is unreachable, and the source worker ends a link bound to a job when the
job ends there (the job always runs on the source). Workers keep the last
list across restarts (`<data>/port-links.json`) so links work while the
hub is down; a link removed during a hub outage ends when the hub is back
or at its TTL (default 8h, `[links] max_ttl`). Disabling the owner cuts
the open connections on both workers (the target refuses new ones). Each
worker caps a link's open connections (`[links] max_conns` in
longarmd.toml, default 64).

**What a compromised worker can do** (it holds its worker key and can run
anything as longarmd):

- As **A**: reach exactly the target ports of links that name it as their
  source, as their owners could anyway (B checks the owner's port there),
  until the links end. It cannot forge or alter grants (the hub's key), use
  another worker's grants (B checks the mTLS identity), reach other ports
  of B, or call anything else on B.
- As **B**: see the traffic of links that target it (it is the endpoint)
  and learn the ids and owners of those links.
- It **cannot**: create, list or remove links (client and admin
  certificates only), use links between other workers, or make the hub's
  relay carry its traffic to workers it has no link with.

**The workers' own policies win.** A grant is the hub's permission, and
like everything the hub sends it can only narrow what a worker allows,
never widen it (as for the [worker-side access
policy](#worker-side-access-policy), [user-owned
workers](#user-owned-workers) and [end-to-end
trust](#end-to-end-trust-the-hub-is-not-trusted-with-access)). Both
workers apply their local policy to the **link's owner**, on every
connection:

| Local policy (on A and on B) | A link of owner *u* works only if |
|---|---|
| tenancy policy | *u* is not disabled (disabling cuts open connections) |
| `[access] users` / `owners` | *u* is a user of the worker (`admins` does not apply: a link is a user's forward, like `Forward.Open` with a client certificate) |
| user-owned worker (owner, shares) | *u* is its owner or it is shared with *u* (by name, team, everyone); an unshare cuts open connections, and the hub removes the link |
| end-to-end trust (`trust.toml` with users) | *u*'s user key is pinned on the worker, **the link carries *u*'s signed consent** (below), and the other worker of the link is endorsed by *u*'s key |

- **The owner's consent (end-to-end trust).** A grant is the hub's word,
  and with end-to-end trust the hub must not be able to grant access. So
  `longarm link create` (and MCP `fleet_link`) on a device endorsed as a
  device of *u* signs the link's spec - link id, owner, A, B, port, listen
  port, expiry, job - with the device's node key and attaches the device's
  endorsement. The hub stores it with the link (it takes id and expiry
  from it, and checks it is well-formed and the caller's) and pushes it
  with the link to both workers. A worker that trusts users accepts the
  link only if the consent's endorsement is by the key it pins for *u*
  (not a denied node), the device's signature over the spec is valid, and
  the link matches the spec exactly (it may end earlier, never later) - B
  checks it on every `LinkTunnel.Dial`, A before it listens and on every
  local connection. A link without consent (created on a device that is
  not endorsed, or made up by the hub) is refused there: `link ls` shows
  "no owner's consent". Workers without trust keep accepting the hub's
  grant alone - there the hub is trusted by design.
- A worker certificate is not a user: on B it passes the role table only
  for `LinkTunnel.Dial` (and the transfer reads), and `[access]` and the owner/shares rule are then
  applied to the grant's owner instead of the calling worker. With
  end-to-end trust the TLS handshake already refuses a calling worker that
  no trusted user endorsed (`pki.TrustPolicy.Check` for a worker
  certificate: endorsed as a worker, under its name, by a pinned key).
  Links demand more - the endorsing user must be the link's owner - so a
  hub can't pair alice's port on B with a worker that alice didn't
  endorse (bob's machine, or a worker it minted), even if B trusts bob.
- A refuses the same way: no listener while its policy refuses the owner
  (`link ls` shows the link as `error`, "refused by this worker's policy"),
  local connections refused (and audited, `link/refused`) once it does,
  and, with end-to-end trust, no grant and no byte to a target that the
  owner's key did not endorse.
- The hub applies the owner/shares rule too: a link's owner must be
  allowed to use both workers when it is created (otherwise "no worker",
  for admins as well), and the hub removes links whose owner loses one of
  them (unshare, team change).
- With end-to-end trust, link both ends to workers the owner endorsed
  (`longarm trust endorse` of each worker's request). A worker endorsed by
  somebody else (a fleet worker endorsed by its machine's owner) can't be
  an end of the owner's links while trust is on there.

**What stays with the hub**: without end-to-end trust a compromised hub
or admin is trusted (as before) - a grant from a hub certificate of the
fleet CA is accepted by every worker of that CA, within the workers'
`[access]` and owner rules. With trust the hub can't create a link: it can
withhold or remove one, and replay a consent the owner gave - re-create
the same link (same id, ends, ports) until the consent's expiry, after the
owner removed it. Keep `--ttl` short for links you don't need long.

**Shared-isolation sources.** In shared isolation every local process
can connect to A's listener, so a link from a shared worker that other
users also run jobs on exposes the target port to them. A doesn't refuse
such links on its own: what it knows locally can't prove that nobody
else uses the machine (with `[access] users` unset everyone the hub
admits may; the users it has seen so far say nothing about tomorrow), and
under end-to-end trust the link exists only because its owner signed
it from her device, naming A. When users are separated, the hub refuses
non-admins a link from a shared-isolation worker to a per-user one; with
trust, that check is the hub's word and the owner's consent is what
counts. Link only from workers where you are the only user (per-user
isolation, or `[access] users` listing just you), or accept that the
others on A can reach the port.

**Unverified streams.** A worker certificate reaches `LinkTunnel.Dial`
before its grant is checked; B gives each such stream 10 s for its first
frame (the grant) and allows 16 of them per calling worker at a time
(`ResourceExhausted` beyond). The grant's hub certificate is checked
against B's certificate revocation list too.

**Network policy.** Tailnets need worker → worker on tcp:7701 for direct
paths ([deploy/hub/README.md](../deploy/hub/README.md)); without it links
use the hub's longnet relay. The relay forwards worker ↔ worker packets
only for pairs with an active link (`longarm-relay` run standalone never
does).

**External relays** (`longarm-relay --hub`, docs/usage.md "External
relays") enforce the same policy without asking the hub per session: the
hub sends them its revocation list and the pairs of the active links over
`HubNode.RelaySync` (relay certificates only; the relay authenticates to the
hub with its CA certificate and the hub only to the relay with its hub
certificate). The relay checks every node certificate against the CA and
the list in the TLS handshake and closes the sessions of newly revoked
certificates. What that means while the hub is away:

- A relay keeps the last list and pairs on disk. A link removed during a
  hub outage keeps relaying until the hub is back, at most 24 hours (then
  the relay drops all worker pairs until it hears from the hub); the
  workers themselves still end it at its TTL. A revocation made while the
  hub is down can't reach anyone anyway.
- A relay that has never received a list (first start, empty disk, hub
  down) refuses every session: it can't know who is revoked.
- Who can run one: whoever holds a relay certificate of the CA (`longarm
  admin issue --role relay` with the CA key, or the hub's `longarm-hub
  issue`). Relays see only end-to-end encrypted QUIC / TLS records, like
  the embedded one; a relay can drop or delay traffic, and it learns who
  talks to whom (as the hub's relay does). Registering makes the hub
  advertise the relay to workers, so a relay certificate is as sensitive as
  the hub's own relay. `longarm admin revoke <relay>` revokes it and takes
  it out of the relay set at once.
- deploy/azure passes the relay's bundle (private key) as a secure
  environment variable of its container group (never on a command line;
  readable by whoever can exec into the container, like the hub's own
  keys). Pulling from an ACR, the relay has its own managed identity with
  AcrPull only: never the hub's, which can read the database replica (and
  with it the CA in identity mode).

## Worker-to-worker copies

`longarm cp w1:src w2:dst` ([usage](usage.md#copy-between-workers-longarm-cp))
and a handoff's direct transfer of commits move a user's data from one
worker straight to another. The grant is the **owner's own word**, given
over the owner's end-to-end mTLS connections to both workers; the hub never
carries it, so it can neither forge nor widen it.

- **Offer** (the owner's client, on the source): this path and what is
  below it, read **as the owner** (per-user isolation: through the owner's
  helper), for **one peer worker** - its certificate name and, from newer
  clients, its node ID as the client verified it - for whoever presents a
  **32-byte random token** the client gives only to the two workers, until
  an expiry (a copy: at most 24 h, revoked by the client when it ends; a
  handoff: 10 minutes, one read). At most 64 copy offers per worker.
  A speed test's offer (`longarm speedtest w1 w2`, at most 2 minutes) has
  no path: it lets the peer send and receive filler (`Copy.Source`,
  `Copy.Sink`; at most 10 s and 1 GiB a direction, two tests at a time)
  and serves no file; a file offer serves no speed test.
- **Reads** (`Copy.List` / `Stat` / `Read`, `Handoff.Fetch`): the only
  RPCs besides `LinkTunnel.Dial` a worker certificate may call. Each one
  checks the offer, the peer's name and ID, the token (constant time) and
  the expiry; paths are relative to the offered path - no `..`, no
  absolute paths, on Windows no `\` or `:` - and a read takes regular files
  only, never a symlink (symlinks in the tree are not copied: they may point
  anywhere).
- **Pull** (the owner's client, on the target): the target dials the source
  with its worker certificate over the port-link legs, checks that the
  source is the node the client named (node ID) before a byte is taken,
  and writes **as the owner**; the source's listing is checked again
  (relative paths only). Data is sha256-verified per file before it
  appears at its path.
- **On every call, on both workers**: a worker with an owner takes part for
  its owner only - not for a user it is shared with, not for an admin of
  another user - and the port-link rules for the owner apply (a user of
  the worker, disabled users, pinned key); with end-to-end trust the other
  worker must be **endorsed by the owner's key**. A worker that changed
  hands or trust after the offer refuses its next read.
- **Relays** carry the pair only while the client holds a temporary,
  per-user pair on the hub (`Fleet.HandoffPair`: the caller's own workers,
  or fleet workers the caller may use; at most 10 minutes, renewed while a
  copy runs).
- Offers, refusals, reads and pulls are **audited** on both workers.

## Forwarded git credentials

`longarm run / sync --git-auth forward` lets a worker fetch a repository
from its host (Azure DevOps, GitHub, any https git server) with the user's
own credential, instead of a credential stored on the worker or shipping
the history from the client ([docs/usage.md](usage.md#fetching-with-your-credential---git-auth-forward)).

**What is forwarded, and for how long it is good.**

- Azure DevOps: an Entra access token whose audience is Azure DevOps only
  (`499b84ac-1321-427f-aa17-267ca6975798`), from `az account
  get-access-token` in the organization's tenant (discovered from the
  `X-VSS-ResourceTenant` header of an unauthenticated request to the
  organization URL - no credential is sent there), or what Git Credential
  Manager hands to `git credential fill`. It is valid for about an hour and
  carries the user's Azure DevOps rights (every organization of that
  tenant the user can reach), not only the one repository.
- GitHub: `gh auth token` - gh's OAuth token or a PAT, **long-lived** (valid
  until revoked) and with the scopes the user gave gh. Forwarding it trusts
  the worker with it beyond the job; prefer a fine-grained, read-only PAT
  for gh on machines whose workers you don't control, or use `--repo .`
  without `--git-auth`.
- Other hosts: whatever the user's credential helper returns (often a
  long-lived password or PAT).

**Who sees it.**

- The client: gets it from az / gh / git (through pipes; never in argv, a
  file or longarm's output) and keeps it in memory until it was sent. A
  queued `run` holds it while it waits for placement.
- The hub: **never**. It is only in the worker-direct requests
  (`SubmitRequest.git_auth`, `Workspace.Fetch`), inside the end-to-end mTLS
  connection to the worker (a longnet relay forwards only TLS records).
  The hub's index and its audit trail get the job spec, which says
  `git_auth: true` and nothing else. With [end-to-end trust](#end-to-end-trust-the-hub-is-not-trusted-with-access)
  the client also verifies that the worker is one the user endorsed before
  sending it.
- The worker: longarmd (and, with per-user isolation, the user's helper
  process, over its stdin pipe) holds it in memory during the fetch. git
  and git-lfs get it from a credential helper (`longarmd
  git-credential-helper`) that asks longarmd over a loopback connection
  with a random one-time key (in the helper's environment; worthless once
  the fetch is over: the listener closes), for the exact protocol, host
  and repository path only - it is never in git's or git-lfs's
  environment, command line or config, which git-lfs copies into
  `lfs/logs` on a fatal error. longarmd then zeroes its copy (best effort:
  the Go runtime, gRPC and the helper's output pipe may hold transient
  copies until the memory is reused). It is never written to disk: not job.json, the status, the
  mirror's or worktree's git config, `FETCH_HEAD`, remote URLs, the audit
  log (`git_auth: true` only), longarmd's log or the job's out.log
  (Authorization header values and the credential are masked in git's
  output and in failure reasons).
- The job: **never** - not in its environment, its stdin, its worktree's
  git config or remotes. A job that wants to fetch more needs its own
  credential (e.g. `--secret-env`).
- The worker's local administrators (and root / SYSTEM) can read
  longarmd's memory and its children's environment while the fetch runs:
  forward a credential only to workers whose administrators you trust with
  it - for an Azure DevOps token for up to an hour, for a GitHub token
  until it is revoked.

**Scope on the wire.** The credential is answered only for the fetched
URL: protocol (https), host with port and repository path (and its `.git`
twin, git-lfs's endpoint) must match exactly (`credential.useHttpPath`;
longarmd checks, not only git's config matching). So:

- **Redirects** are refused for the whole fetch (`http.followRedirects=false`
  for git; git-lfs asks the helper per URL, and another host or http gets
  nothing): the fetch fails with "the remote redirected ... use the final
  URL". (A URL-scoped `http.extraHeader`, the first design, was replayed by
  git to a redirect target - another host, or http - on the requests after
  the redirected discovery.)
- **The LFS endpoint** is pinned to the fetched URL's (`lfs.url` in the
  fetch's config, which wins over a repository's `.lfsconfig` `lfs.url` /
  `remote.*.lfsurl`); LFS downloads on a storage host get their own
  short-lived URLs from the LFS API, not the credential.
- **Submodules** are never fetched (`--no-recurse-submodules`; nothing
  recurses into them).
- **Traces** are off for every git and git-lfs run of the worker (fetch,
  ls-remote, worktree, checkout, LFS): `GIT_TRACE*`, `GIT_CURL_VERBOSE` and
  `GIT_TRANSFER_TRACE` from longarmd's environment are removed (by name,
  ignoring case), never set to `0` - git turns curl tracing on when
  `GIT_CURL_VERBOSE` is set at all, which put the remote's response
  headers into job logs in the first release of this feature; trace2 is
  forced off (`GIT_TRACE2*=0`, its targets can come from git config);
  `GIT_TRACE_REDACT=1`. Lines with `Authorization`, `Proxy-Authorization`,
  `Cookie` or `Set-Cookie` headers are dropped from everything forwarded
  (the job's log, errors, failure reasons), and bearer / basic tokens are
  masked anywhere. `[workspace] git_trace = true` in longarmd.toml keeps
  the inherited trace variables for debugging (the redaction and the line
  filter stay). `<mirror>/lfs/logs` is removed after an LFS fetch.
- Only https URLs get it (the client refuses http, the worker too; a job's
  `GH_TOKEN` keeps working over http as before, also scoped to the exact
  URL now).
- The worker's credential helpers are switched off for that fetch: a
  refused credential fails the fetch instead of falling back to the worker
  account's own credentials, and no helper stores the forwarded one.

**Shared mirrors.** In shared isolation the workspace mirror is shared by
the worker's users: a commit a job fetched with user A's forwarded
credential stays in the mirror. A later job that names such a commit
(`--repo <url> --ref <sha>`) does not fetch it again, but it is not checked
out on A's authority either: the job first proves its **own** access to the
remote - one `git ls-remote <url> HEAD` (protocol v2 lists that ref only; no
objects) with the job's forwarded credential, else its `GH_TOKEN` secret,
else the worker account's own credentials, exactly what a fetch would have
used. Refused: the job fails (exit code 126) like a refused fetch (`the
forwarded credential was refused` / `the worker could not authenticate`).
`Workspace.Fetch` (remote-first shipping) checks the same way when every
requested base commit is present already; refused, the client ships what
the worker lacks itself (it has those objects anyway). Jobs without
forwarding keep using the worker's own credentials, as before this
feature: a remote the worker account can read is readable for every user
of a shared worker. Per-user isolation keeps mirrors per user and skips the
check (a user's mirror only ever holds what that user fetched or shipped).

## Forwarded agent credentials

`longarm run / exec / session start / attach --agent-auth` (and `auto`, the
default, when the command is `claude` or `copilot`) forwards the
credentials of coding agents from the client to a job
([docs/usage.md](usage.md#agent-credentials---agent-auth)). Workers need no
agent logins, and the credentials are not stored on them.

**What is forwarded, and for how long it is good.**

- **Claude Code.** The `env` block of the client's `settings.json` and
  `ANTHROPIC_API_KEY` / `CLAUDE_CODE_OAUTH_TOKEN` from its environment.
  - An API key or a proxy token is good until it is revoked.
  - A `claude setup-token` token is good for about a year and can be
    revoked on its own.
- **Copilot CLI.** A GitHub token (`COPILOT_GITHUB_TOKEN`). gh's OAuth
  token is good until revoked and carries all the scopes gh has, not only
  Copilot.
- **gh** (opt-in). The same kind of GitHub token, as `GH_TOKEN`.

**Never forwarded: a Claude subscription's OAuth refresh token**
(`~/.claude/.credentials.json`, the macOS keychain).

- A refresh token is the account's long-lived credential. Whoever holds it
  can mint new access tokens for as long as the session lasts: it is the
  login itself.
- It cannot be limited to one job or revoked for one machine. Revoking it
  means signing out everywhere.
- It rotates when used: a worker refreshing with a copy can invalidate the
  client's own login, or the other way round.
- Copying it to a worker would leave the account usable from that machine
  long after the job.
- longarm skips it and says what to do instead. `claude setup-token`
  makes a separate token for this purpose that can be revoked on its
  own. Or use an API key or a proxy token.

**Who sees it.**

- **The client.** It reads `settings.json`, the environment, `gh auth
  token` (through a pipe) and the optional Copilot token pool, and holds
  the values in memory until the request is sent. It never prints them.
  stderr names the agents and the sources (`claude: settings.json env`);
  a malformed settings file is reported without quoting it.
- **The hub: never.** The credentials travel only in the worker-direct
  request (`secret_env`), inside the end-to-end mTLS connection to the
  worker. Placement only picks the worker.
  - The hub's job index and its audit trail get the job spec: the
    forwarded agents' names (`agent_auth`), the names of the secret
    variables and, as for `-e`, the plain settings (for example
    `ANTHROPIC_BASE_URL`), unless the worker hides job details.
  - Telemetry records the agents' names only.
- **The worker.**
  - longarmd holds the credentials in memory and hands them to the job's
    shim over its stdin pipe. They are never in `job.json`, the status,
    the audit log (`agent_auth` and `secret_keys` are names only) or
    longarmd's log.
  - The job's log and session transcript mask their exact values. Like
    any redaction, this cannot catch a transformed value (base64, split
    across writes by the program itself).
- **The job, and everything it runs.** The agent, its tools, its MCP
  servers, and every command it executes can read the job's environment.
  This is the point of forwarding, and the main risk:
  - an agent running unattended in bypass/yolo mode will run whatever a
    prompt, a repository file or a web page talks it into, including
    sending the credentials somewhere;
  - forward only what the job needs (`gh` is opt-in for that reason);
  - prefer narrow permission flags;
  - use tokens you can revoke.
- **Copilot's own cache.** Copilot CLI may persist what it gets in its
  `COPILOT_HOME`.
  - longarm gives every job, session and exec a fresh private
    `COPILOT_HOME` under the worker's data dir
    (`agent-home/<j|s|x>-<id>-<random>`). It is accessible only to the
    account the job runs as.
  - It is removed together with the job or session (GC after `[gc] keep`,
    `longarm admin gc`), right after an exec, or after an hour if nothing
    refers to it.
  - Until then, whatever Copilot wrote there is on the worker's disk.
  - `-e COPILOT_HOME=...` opts out of the private home, and Copilot then
    writes where you said.
- **The worker's administrators** (and root / SYSTEM) can read any
  process's environment. Forward only to workers whose administrators you
  trust with the token.

**Which workers.** The client decides before anything is read or sent
(`internal/agentauth.Check`). It uses the worker's `Node.Info` (its
isolation, its owner, whether it is an admin worker), the hub's record of
the worker, and, under end-to-end trust, the worker certificate's
endorsement.

- **Your own workers, and workers the hub doesn't know** (workers.toml):
  yes. Under end-to-end trust, "your own" means endorsed by your user key
  (see below).
- **Somebody else's worker** (shared with you, or a fleet worker):
  - **with per-user isolation:** yes. The job runs as your own OS
    account, and other users' processes cannot read its environment (see
    [Per-user OS isolation](#per-user-os-isolation-on-workers)).
  - **with shared isolation:** refused. Every user's jobs run as the same
    OS account, so another user's job could read yours.
    `--agent-auth-shared-ok` overrides this with a warning. The MCP tools
    cannot override it.
- **Admin workers** (SYSTEM): never with `auto`. Only when the agent is
  named, and only to your own admin worker.

**Whose word counts.**

- **Isolation** comes only from the worker's own `Node.Info`, over the
  mTLS connection the client verified. The hub's listing is not used for
  it.
- **The admin flag** comes from the worker's own report. Without
  end-to-end trust, the hub's record counts too: either one makes the
  worker an admin worker, which is the stricter choice. Under end-to-end
  trust, only the endorsed worker's own report counts. The isolation mode is the worker's local
  configuration (`[isolation] mode`), so even under end-to-end trust it is
  the worker's own assertion. That is acceptable: under end-to-end trust,
  the worker is one the user endorsed.
- **Ownership without end-to-end trust:** the hub's record of the worker's
  owner counts. So does the owner the worker reports, which the hub pushed
  to it. This is by design: the hub runs the CA and could issue any worker
  certificate anyway, so a client that does not require end-to-end trust
  trusts the hub, ownership claims included. A malicious hub could claim
  that a shared worker is yours and so get your agent credentials
  forwarded there without `--agent-auth-shared-ok`. If you don't trust
  the hub with that, turn end-to-end trust on.
- **Ownership with end-to-end trust** (`longarm trust require on`): neither
  the hub's record nor the worker's (hub-pushed) owner counts.
  - A worker is yours only if its certificate carries an endorsement of
    its node key signed by this device's own user key (`longarm trust
    init` / `import-key`). That is the same endorsement the TLS check
    verifies, which no hub can forge.
  - A worker endorsed by another user you trust (`longarm trust
    add-user`), or claimed to be yours without your endorsement, is
    somebody else's. It gets credentials only with per-user isolation, or
    with `--agent-auth-shared-ok`.
  - An admin worker gets credentials only if it is endorsed by you.

**The decision is bound to the node it was made for.** The client checks
the rules on one RPC. The credentials then go out on later RPCs, which
gRPC may send over a new transport after a reconnect or a re-raced leg. So
once it decides to forward, the client pins the connection to the node
whose certificate it checked:
- that node's end-to-end trust node key, else the certificate itself;
- every later transport of the operation must present that node, or the
  dial fails ("worker identity changed", not retried) before a single call
  goes out on it.

This covers `run`, `exec`, `session start`, `attach` and the MCP tools,
and their retries. Without it, a hub could route the check to your own
worker and a reconnect to another node of the same name: one endorsed by
another user you trust.

`attach` sends secrets and agent credentials only in its first open (the
one that may create the session). A re-attach after a disconnect carries
none and never re-creates the session.

The worker does not check these rules: it cannot tell a forwarded agent
credential from any other `--secret-env`. They protect the user's own
credentials from the user's own mistakes. Isolation between users is what
the worker enforces.

## What is not isolated (known gaps)

Level 2 keeps users apart through the OS's user separation, not through
containers. These remain:

- **Loopback networking between users on one worker** on Windows, and on
  Linux without nftables or with `[isolation] loopback = "allow"`: B's
  process can connect to A's dev server on `127.0.0.1:3000` directly (only
  Longarm's own forwards check the port's owner). On Linux with the default
  rules ([above](#loopback-between-users-linux)) TCP is refused; UDP
  datagrams still reach another account's socket (only its replies are
  dropped), and unix sockets are not covered. Bind dev servers with
  authentication, prefer unix sockets in the user's home, or use level 3
  (network namespaces).
- **Process lists.** On Linux every account sees every process and its
  command line in `/proc` unless `/proc` is mounted with
  `hidepid=invisible` - longarmd warns at start. Do it:
  `mount -o remount,hidepid=invisible /proc` and in `/etc/fstab`
  (`proc /proc proc defaults,hidepid=invisible 0 0`). On Windows other
  users' process **names** are visible (not their command lines or
  memory).
- **World-accessible OS objects** the workloads create themselves: files in
  shared places (`/tmp` - the umask of 077 makes new files private,
  `C:\Users\Public`, `C:\ProgramData`), named pipes and shared memory with
  permissive default ACLs, abstract unix sockets. Workloads should keep
  their data in their home, worktree or `TMPDIR`.
- **Shared isolation mode.** Without `mode = "per-user"` (and on macOS)
  every workload runs as the same service account: the API hides other
  users' jobs, sessions and process lists, but any job can read the service
  account's files - including other users' worktrees and logs - and every
  local process can use every port link listening on that worker. (Port
  forwards reach only the worker's loopback ports unless `[forward] targets
  = "any"`; before that setting existed they reached any address the worker
  could reach - see "Upgrading: forward targets" under Operations.) Use it
  only for people who trust each other.
- **Fleet-wide quotas** are enforced by the hub's scheduler. A client that
  submits to a worker directly (`longarm run --on w1`) is bound only by the
  per-worker quotas there.
- **Disk space** is not limited per user (GC still collects old jobs and
  mirrors); neither is network bandwidth.
- **Admins** see and do everything (including attaching to others'
  sessions) on workers whose owner did not limit them with `[access]`;
  worker administrators can read everything on their machine; the hub can
  submit jobs as any user to workers with `[hub] remote_jobs = "all"`.
- **Disabling a user** refuses new calls at once and closes the user's open
  connections on the hub and - when the policy arrives, within seconds - on
  every worker; jobs that are already running keep running (kill them, or
  remove the user with `--purge`).
- **Windows profiles** stay loaded until reboot if longarmd itself is killed
  (not stopped); a later purge then removes the account but leaves
  `C:\Users\la-<user>` until the next reboot.
- **Side channels** (CPU caches, timing, `/proc/meminfo`-style aggregates,
  the hub's node metrics) are out of scope.

## What admins see

With multi-tenancy (see [When users are separated](#when-users-are-separated))
a hub admin - an admin certificate or an administrator's panel login - sees
machines and jobs **exactly as its user does**: `longarm ls`, `ls -o wide`,
`worker ls`, `jobs`, `sessions`, the MCP tools, the tray, `longarm admin
nodes`, the hub's event stream and the panel's "Nodes" and "Jobs" pages
show the admin's own workers and devices, the workers shared with it and
the fleet workers (no owner), and the admin's own and team-shared jobs.
There is no flag or toggle that widens this, and admins see no other
users' audit details either (below). Another user's private worker
(owner not the admin, not shared with it) and another user's admin worker
are not listed, streamed, placed on or named anywhere in those views; the
admin's own `run --on auto` / `exec auto` never lands on them (the hub
places with the admin's user, like any user's, and the client-side pick
only knows the workers the hub listed). This is a hub-side rule: it applies
to every client version.

"Its user" is the Longarm user of the sign-in: one account of one provider
(an Entra object ID, or a Google, Apple or personal Microsoft account's
subject) is one user, whatever its role. The same e-mail address at two
providers is two users, and being in a provider's `admins` list changes
the role, never whose machines an account sees. Worker certificates never
act as a user (not as their owner, not as an admin), whoever linked them.

An admin can't make itself credentials of another user: a user-bound join
code or a panel login from an admin bootstraps a new user only - not a user
who has machines, who signs in with an identity provider, or who has
another user's worker shared with it (checked again when the code is used).
An admin can't add its own user to a team either (`admin team add`, `user
set --teams`): membership opens what others share with the team. Teams as
such are administered by admins, though - a worker or job shared with a
team is shared with whoever the admins put in it (audited: `teams/set`,
`users/add`); share with users by name to rule that out.

The **only fleet-wide view** is `Admin.FleetSummary` (`longarm admin
summary`, the panel's "Fleet" page, `GET /api/admin/summary`): per user the
number of workers, admin workers and devices and how many workers are
online, the workers' version histogram (for rollouts) and - with `--rows` -
each user's machines by version (workers, online, devices per version).
Aggregates only: it never carries device or worker names, node IDs, host
names, OS, last-seen times, endpoints, labels, CPU / memory, processes,
agent sessions or jobs, and nothing per machine that could be joined back
to a device. Every request is audited (`fleet/summary`). Clients have no hub
session: their online state is not known.

Other admin answers follow the same line:

| Admin path | What it shows of other users' machines |
|---|---|
| `admin nodes`, `ls`, tray, panel "Nodes", events (`node`, `metrics`, `job`, `queue`) | nothing (a count on stderr after `admin nodes`) |
| operations by name or node ID: `admin approve / revoke / drain / label / rename / profile`, `worker label / share / remove / rename`, `admin tailnet rekey`, toolchain apply, `admin audit --node` | other users' workers and devices are "no node" / "no worker", word for word the answer for an unknown name, ID or ID prefix - they are no candidates of the target ([Node identity](#node-identity)), checked before anything is done; fleet workers, the admin's own machines and infrastructure nodes (relays, release credentials) as before |
| `admin kill <id>`, `admin logs <id>`, `admin run <worker>` | jobs are read and killed as their reader: another user's job is "not known to the hub" (checked before it is resolved to a worker, so neither the answer nor the audit names its worker); a named submit to another user's worker is "no worker" |
| `admin user ls`, panel "People", `admin user remove` | device and worker **counts** per user and the number of active jobs - not the memory they reserve; `remove` revokes them all and reports a count |
| `admin join-codes`, panel "Add machine" | the codes the admin created, its own user's, and fleet worker codes (no owner); other codes - other users' and unowned client codes other admins made - are left out; `used_by` reads "used" unless the admin may see the enrolled machine |
| release rollouts (`admin release status / push`) | counts of canary / targeted / updated / failed / waiting workers; names only of the workers the admin may see ("+N of other users"); a push that no worker can take fails with a count ("3 worker(s) can't self-update (1 you may see: w1)") |
| toolchain profiles, `admin tailnet status`, `admin links` | only the machines the admin may see; a hidden canary or failing node reads "(another user's machine)" |
| `link ls --all`, panel "Port links" | the admin's own user's links only (a link carries its job, creator and consent); removing another user's link by id answers with the id only |
| audit log (`admin audit`, panel "Audit") | only the records about the admin's own user - by the attribution **recorded when each record was written** (the acting user, and the user it is about: the worker's owner, the link's owner, the user changed), never by today's ownership, so a revoked and re-enrolled name doesn't reopen old records; records from before attribution count by their own `user` field only, otherwise only in the operators' trail. A hub record of the admin's own action on another user's things (removing the user or its link, labelling its worker) shows time, actor, action and that user only. Everything else is **counted by method** ("N records of other users not shown") - in the unfiltered log and the hub's own records (`--node hub`) only: a machine `--node` filter is checked first (another user's machine answers like an unknown one: nothing) and its answer counts nothing it doesn't show. `users/remove` records count the revoked machines instead of naming them |
| actors everywhere (event messages, join codes' `created_by`, users' `created_by`, jobs' `submitted_by`, audit `who`) | another user's device appears as its role and user ("labels changed by admin bob"), never by name |
| events (`Fleet.Events`, the panel's `/api/events`, the daemon/tray stream) | every kind goes through one projection: job events for jobs the admin may read, node and metrics events for machines it may see (an event without a node record only for a known, visible node), its own queue events; each kind keeps only its own fields, messages projected; fleet administration events (rollouts, link reports) are not streamed |

Without multi-tenancy (one user, no owned or per-user workers) everybody
sees everything, as before.

**The complete audit trail** is not an admin-role read. It stays in the
hub's database (`<data>/hub.db`, table `audit`: every forwarded worker
record and every hub action, unprojected) and the hub's own log (machine
names of a removed user's revoked devices, for example). Both live on the
hub's host - for the Azure deployment its file share and, with
`enableLogAnalytics`, the Log Analytics workspace - so only whoever operates
the hub, on Azure the subscription's owners, reads them: `longarm-hub audit
[--node N] [--json]` on the hub host (or `az container exec`). The
Application Insights telemetry carries no audit content (it is scrubbed,
[telemetry.md](telemetry.md)). A security investigation of another user's
activity therefore goes through the cloud subscription and its access
control, not through the app's admin role: being a Longarm admin (an Entra
admin group, an admin certificate) is not meant to grant reading everybody's
commands and sessions.

The rule is the hub's. Worker-side enforcement is unchanged: a fleet
worker still lets an admin certificate list its jobs and sessions directly
(`[access] admins`, [above](#worker-side-access-policy)), and whoever runs
the hub (its database, the CA key) is trusted with everything the hub
knows - the protection against hub insiders is the worker-side pinning
and [end-to-end trust](#end-to-end-trust-the-hub-is-not-trusted-with-access).

## Audit trail

Every worker writes one JSON line per security-relevant call to
`<data>/audit.log` (who, what, where; denied calls too) and forwards the
lines to the hub (`longarm admin audit`, the panel). For the machine's
owner the hub's copy is not enough: the hub and its admins could change or
drop it. Two things add accountability that doesn't depend on them:

- **Hash chain.** Every record carries `"seq"` (1, 2, ...) and `"prev"`,
  the hex SHA-256 of the previous line (`""` for the first line of the
  file). `longarmd audit verify [--file PATH]` checks the chain and the
  seq numbers and prints `ok: N records` or the first broken record (line,
  seq, reason; exit code 1): an edited, deleted, inserted or reordered line
  is found. A chain restarts (`"method": "audit/chain-start"`, with the
  reason) when longarmd finds a log written before chaining, a line cut
  off by a crash, or a file that changed behind its back; `verify` lists
  those places.
- **Sinks** (`[audit]` in longarmd.toml, [usage](usage.md)): a copy of
  every record goes to places the owner controls - another file (a USB
  disk, a mount), a syslog server (UDP or TCP, RFC 5424, facility auth), a
  webhook (HTTPS POST of NDJSON batches, optional bearer token). Delivery
  runs in the background: a slow or dead sink never delays a call. Each
  sink queues up to 10 000 records (16 MiB); when that overflows the
  oldest are dropped and a chained `"audit/dropped"` record with the sink
  and count follows. Failing sinks are retried with backoff (up to 1 min)
  and logged at most once a minute; at stop longarmd flushes for up to
  2 s. Records may arrive twice after a retry (compare by `seq`/`prev`).
  An invalid `[audit]` section keeps longarmd from starting.

Port links are in the same chained log on both workers: `link/added`
(each link the hub's list brings, with owner, ends, port and expiry;
`"saved": true` when restored from `port-links.json` at start) and
`link/ended` (with the reason) on both; every `LinkTunnel/Dial` on the
target (accepted with the target, or denied with why); `link/refused` on
the source for local connections its policy or per-user check refused.

What this does **not** protect against: the chain is no signature.
Someone who can write the worker's disk (an administrator / root of the
machine) can rewrite audit.log with a recomputed chain, change its last
line unnoticed by `verify`, or stop longarmd. The protection against them
is the off-machine copy: compare audit.log with a sink's copy (the same
lines and hashes; `verify --file` checks a copy, which may start
mid-chain). Records written while longarmd was stopped don't exist, and
what a sink lost to an overflow is only counted.

## Sign-in with Microsoft Entra ID

With `[auth.entra]` (docs/usage.md "Sign in with Microsoft Entra ID") the
hub issues certificates and panel sessions to whoever Microsoft vouches for,
instead of to holders of a join code or a panel password: **the hub vouches
for the user after verifying the Microsoft token**. It checks every token
itself - RS256 signature against the tenant's published keys (fetched from
`<authority>/<tenant>/discovery/v2.0/keys`, cached, refetched for an unknown
key at most once a minute; `none` and HMAC algorithms are refused), issuer
`<authority>/<tenant>/v2.0`, tenant (`tid`), audience (the hub's app: access
tokens `<client id>` or `api://<client id>`, ID tokens `<client id>`),
expiry and not-before (2 minutes of skew), an object ID (`oid`), and:

- `longarm login` (Enroll.EntraJoin, no certificate needed, rate limited per
  IP like join): the delegated scope (`scp` contains `longarm.connect`), or
  an app-only token of an app listed in `apps` (CI, acting as its configured
  user, never as an admin);
- web sign-in: the nonce of this sign-in. State, nonce and PKCE verifier
  live in an HMAC-signed, HttpOnly, SameSite=Lax cookie for 10 minutes,
  each state is accepted once, the target after sign-in is a path on the
  hub, and only top-level navigations start a sign-in. In spa mode the
  browser redeems the code (no client credential exists) and posts the ID
  token, same-origin only; app-only tokens never open panel sessions.

What it changes:

- The Entra tenant becomes an authority over the hub: anyone it lets sign
  in (narrow with `allowed`) gets a client certificate of their own user,
  and whoever matches `admins` gets an **admin** certificate. An Entra
  account takeover, or a too broad `admins` entry like `*@domain`, is an
  admin compromise of the hub. Users are tied to the Entra object ID, not
  the UPN, so a renamed or reused UPN doesn't inherit another user.
- Tokens are never logged or stored (the hub logs the user, UPN, object ID
  and why a token was refused; sign-ins are audited as `entra/login` and
  `entra/panel-login`, users it creates as `users/add` by `entra/<upn>`).
- `longarm login` sends the token to the hub over TLS verified like `longarm
  join`: pin the CA with `--ca-fingerprint`. Without a pin (trust on first
  use) a man in the middle could relay the token - valid about an hour and
  only for this hub's app - to the real hub and enroll a device as the user.
- **End-to-end trust still applies on top**: a device enrolled by Entra
  sign-in binds its node key like any other, and workers with trusted users
  refuse it until the user's key endorsed it (`longarm trust ...`). Entra
  sign-in replaces the join code, not the user keys - the hub (and now the
  Entra tenant) still can't mint access to such workers.
- `longarmd login --az` (EntraJoin with kind `worker`) enrolls a worker
  owned by the token's user: approved at once, a worker certificate, never
  admin. App-only tokens (`apps`) may not: a CI app acting as a user must
  not be able to add machines that user's jobs get placed on.

### Pairing (`/link`)

`longarm login` without az and `longarmd login` enroll by pairing, a device
authorization flow run by the hub (Microsoft's device code flow is often
blocked by tenant policy): the machine sends its CSR (Enroll.StartLink,
no certificate needed) and shows the hub's `/link` address and a user code;
a person signed in to the panel types the code there and approves; the
machine collects its certificate (Enroll.PollLink with a poll token only it
has). **Approving is signing in: the approver becomes the owner** - a
client is the approver's device (admin certificate only for `admins`,
rules re-checked at approval: `allowed`, disabled users), a worker the
approver's own worker, never admin.

The hub reports the panel's configured account providers with the code;
without an identity provider, approval uses a panel login (password + TOTP).
`public_url` is the panel URL advertised to devices. Without it, a
loopback-only HTTP panel stays loopback-only: remote devices get a local
URL and a routing hint (for example an SSH tunnel), not a newly exposed
listener. This does not change CA pinning or the approval checks.

The danger is phishing: an attacker starts a pairing on *their* machine
and gets a victim to approve it - then the attacker's machine holds the
victim's client certificate, or (worse, and quieter) the victim's jobs get
placed on the attacker's "worker". Hence:

- **The code is typed, never in a link.** `/link` ignores codes in the URL
  and the device opens `/link` without one, so "click here to finish
  signing in" can't carry an attacker's code; the page says to enter only
  codes from a device you are setting up yourself.
- **The confirmation shows what asks**: worker or client, the requested
  name, host name, OS/arch, version, the address the hub saw the request
  from, the node key ID of its end-to-end trust binding (compare with
  `longarm trust show` / `longarmd trust status` on the device), and how long
  ago it started; for workers: "Only confirm if this is your machine: jobs
  you run may be placed on it."
- **Short-lived and single use**: codes are 8 characters of a 20-letter
  alphabet (consonants: no words, no look-alikes; 20^8 = 2.6e10), live
  10 minutes, are spent by the first approve or deny (a failed approval
  tells the device why), and pairings live in the hub's memory only (a
  restart forgets them), each a minute past its expiry at the latest. An
  approved certificate is handed out once, before that, and only while the
  node is still approved (revoked meanwhile: "denied", no tailnet key).
  What a pairing keeps is bounded: the CSR (at most 8 KiB, one PEM block -
  the limit of every enrollment - re-encoded; dropped once decided or
  expired) and short, printable device fields. StartLink is rate limited per address like joins;
  at most 5 pending pairings per address and 200 in all; polls faster than
  the 5 s interval are refused (the client slows down); code lookups on
  `/link` are rate limited per address and per user (10, then one per 10 s):
  guessing a code would enroll someone else's machine as one's own. The
  device prints whose it became ("owned by ...", "signed in as ...").
- **Only real sign-ins approve**: with `[auth.entra]` or a personal-account
  provider (`[auth.google]`, `[auth.apple]`, `[auth.microsoft]`), a panel
  session that a provider's sign-in opened (marked by an HMAC cookie bound
  to that session); password logins - perhaps a shared admin account -
  can't. Only hubs without any provider accept any panel login of a
  Longarm user.
- **CSRF**: the forms are POST only, need an `Origin` of the hub and (when
  the browser sends it) `Sec-Fetch-Site: same-origin`, and carry a token
  HMAC-bound to the session, the step and the pairing (10 minutes); the
  page has a strict CSP and can't be framed.
- **Both roles, one approval, said so**: a pairing of kind `both` (one
  machine as the approver's client device and own worker: `longarmd login
  --role both`, the install scripts' `--role both`, the tray) carries two
  CSRs, longarm's key and longarmd's, each with its own node key. The
  confirmation says in bold that approving does two things - a device
  that acts as you, and a worker your jobs may be placed on - and lists
  both names and both node key IDs; both warnings apply. The approval
  enrolls the worker first, then the device; if the device fails the
  worker is revoked again, so the machine never collects one half. The
  result (both certificates) is handed out once, and only while both
  nodes are still approved.
- Audited on the hub: `link/start`, `link/approve` (with the node or the
  error; kind both: the worker too), `link/deny`, `link/expire` - who,
  kind, name, host, address.

The poll token, the code and the CSR are not secrets an observer can turn
into a certificate: the certificate is useless without the machine's
private key, which never leaves it. The hub's CA is pinned (`--ca-fingerprint`,
built into the install scripts, or bootstrapped over HTTPS: "First contact"
below): pairing runs over the same TLS as join.
**End-to-end trust is still recommended**: a pairing approved by mistake
(or an Entra account takeover) yields at most a certificate the hub signed;
workers and clients that require endorsements still refuse the device until
your user key endorses it.

### Signing in again

A machine that is signed in already - by a join code (say an admin
certificate `admin/<user>-<machine>`, its session worker and its admin
worker), an earlier sign-in, another account, another hub - is never
re-enrolled silently. `longarmd login`, the tray and `signin.SignIn` first
read what the machine holds (the device's certificate in longarm's config
dir, the worker's in longarmd's data dir) and stop, naming it, unless the
user agreed (`longarmd login --force`; the tray's "Replace and sign in"
after a confirmation that lists the identities and what changes). Running
`longarm login` again is that agreement for the device (its documented
use); another hub's certificate still needs `--force`. An expired
enrollment of the same hub is replaced without asking - its sign-in ended.

Replacing goes through the pairing, with **proof of possession**: the
StartLink request carries each replaced node's current certificate and a
signature by its key over the SHA-256 of this pairing's CSRs (domain
separated: `pki.ReplaceMessage`). The hub accepts it only for a node of its
own CA that is enrolled and not revoked (an expired certificate only if it
is the node's latest), for the matching kind (a device for kind client or
both, a worker for worker or both; at most one each), never an admin
worker (its key is SYSTEM's: it signs in by itself). A certificate alone is
no proof - certificates aren't secret - and a proof is bound to the new
keys, so it can't be replayed for another pairing (tested).

At the approval the hub **revokes the replaced nodes first** (what their own
`leave` would do - whoever holds their keys can do that anyway), audited
as `link/replace`, then enrolls the new parts for the approver. The worker
keeps its name. **Ownership never moves**: the new worker is the
approver's, a fresh record; the replaced worker's sharing, profile, labels
and machine pairing carry over only when the approver *is* its owner - the
hub knows it is the same person because the approver's sign-in maps to
that Longarm user. A worker or device of another user (a join code's
`admin/<user>`, a fleet worker) is removed, not given to the approver:
nothing of it - sharing, jobs, admin rights - becomes the approver's, and
whoever enrolled it sees it revoked. The `/link` page says, before Approve,
that the machine is signed in already and lists each replaced node: "your
worker `<name>` ... keeps its name and sharing" for the approver's own,
"a worker enrolled for another account: it is removed ... It does not
become yours" otherwise - without naming the other account or its node
(docs: "What admins see"). Signing in to another hub only overwrites the
local certificate; the old hub keeps listing the node until it is removed
there.

The admin worker is not part of this: when it is signed in it stays as it
is (owned and pinned to its owner, `[access]`); the tray says so and how to
move it (disable it, then turn "Admin commands" on again - one approval).

### First contact (domain-only sign-in)

The hub's gRPC port presents a certificate of the hub's own CA, which no
system trusts; a node must pin that CA before it sends a CSR or a token.
`--ca-fingerprint` (and the install scripts, which carry it) pins it
explicitly. `longarm login <domain>` / `longarmd login <domain>` without it
**bootstrap the pin over the web PKI**: they fetch
`https://<domain>/ca.crt` (and the gRPC address from
`https://<domain>/.well-known/longarm-hub`), verifying the panel's HTTPS
certificate (Let's Encrypt, `[https]` or the reverse proxy's) with the
system's normal roots, and pin the CA's SHA-256 fingerprint exactly as
`--ca-fingerprint` would; the gRPC connection then refuses any other CA.
The fingerprint is printed.

**Trust model**: for this first contact the machine trusts DNS and the web
PKI for the domain the user typed - the same trust as opening the panel in
a browser to approve the sign-in, which every Microsoft sign-in needs
anyway. Whoever can obtain a publicly trusted certificate for that domain
(or controls the TLS front of the panel) can hand out another CA, exactly as
they could serve a fake panel. Guarded against: plain HTTP (an `http://`
hub or a panel answering HTTP on the https URL is refused), redirects
leaving https or the host, answers that are not one PEM CA certificate,
and a well-known document naming another CA than `/ca.crt` serves. After
the first contact nothing depends on the web PKI: the pinned CA is stored
with the certificate (`tls/ca.crt`), renewals and later sign-ins to the
same hub use it. Use `--ca-fingerprint` (from `longarm-hub ca show`, over a
channel you trust) where DNS or the web PKI is not trusted, and for hubs
without a public HTTPS panel, which fail with a message asking for it.
`longarm join` / `longarmd join` with join codes keep their behavior
(`--ca-fingerprint`, else trust on first use with a warning).


## Sign-in with Google, Apple, GitHub and personal Microsoft accounts

With `[auth.google]`, `[auth.apple]`, `[auth.github]` or `[auth.microsoft]`
(docs/usage.md "Sign in with a Google, Apple, GitHub or personal Microsoft
account") the hub
vouches for whoever the provider vouches for, like with Entra, through the
web sign-in only (the panel, and `/link` for devices and workers):

- **Authorization code flow, redeemed by the hub** with its client
  credential (Google, Microsoft: a client secret in a file; Apple: an ES256
  JWT the hub signs per sign-in with the team's key, valid 10 minutes). The
  browser never sees a token. A sign-in's state is single use and travels
  in a short-lived cookie MAC'd with a key in the hub's database, bound to
  the provider it was started for (a state of one provider is refused at
  another's callback); a nonce binds the ID token to it; Google and
  Microsoft also use PKCE (S256). Apple posts the result back
  (`form_post`), so its state cookie is `SameSite=None` (still `Secure`,
  `HttpOnly`, path `/auth/`, 10 minutes).
- **ID tokens are checked by the hub**: RS256 signature against the
  provider's published keys (the same cached JWKS client as Entra's), issuer,
  audience = the hub's `client_id`, expiry and not-before, nonce, a subject;
  for `[auth.microsoft]` the consumer tenant
  (`9188040d-6c67-4c5b-b47c-a35d26f2fe1d`): work accounts are refused there.
- **GitHub has no ID token** (an OAuth app, not OpenID Connect): the hub
  redeems the code (client secret, PKCE; no nonce) for an access token
  with `read:user user:email`, reads `/user` and `/user/emails` from
  GitHub's API over TLS and drops the token. The subject is the account's
  numeric ID, never its login (logins can be renamed and taken by somebody
  else); the address is the primary one, only if GitHub marks it verified.
- **Identity = provider + subject**, never the e-mail address: an address
  that changes or is reassigned doesn't move an account to another user.
  The address names the user and is matched against `admins` / `allowed`
  only when the provider vouches for it (Google and Apple: `email_verified`;
  Microsoft accounts: the sign-in name). Subjects are compared exactly
  (case-sensitive), Entra object IDs as before.
- **No other path**: no token sign-in over gRPC (`EntraJoin` stays Entra's),
  no app-only identities.

## App review sign-in

`[auth.review]` (docs/usage.md "App review sign-in") is a user name and a
password for app store reviewers, checked by the hub itself (argon2id,
the panel's hash format; the user name compared in constant time) at
`/auth/review`. It is weaker than every other sign-in - one factor, a
password the operator hands out - so its powers are narrow:

- **It only approves `/link` codes**, as the one configured Longarm user:
  client devices (never an admin certificate, whatever `admins` says) and
  owned workers. Pairings that are or include an admin worker are refused.
  A disabled or removed user approves nothing.
- **No panel**: the session's login is `review:<username>`, which no panel
  account can be named; `/api/*` refuses it (403), `/status` shows the
  login form, `/account/delete` refuses it. The session also carries a
  MAC'd mark of its own (like the identity providers' mark, with another
  label); both are needed. It lasts an hour.
- **Guessing**: the form needs a token bound to a cookie of the page;
  posts must be same-origin; attempts count against the login limiter per
  address and per user name.
- **Audited** as `review/<username>` (its sign-ins: `review/panel-login`,
  with the address).

The risk is what that user can do: whoever has the password links
devices that act as the review user and workers it owns, and sees what
that user sees from those devices. Use a review-only user with nothing
shared with it, a long random password, and remove the block (and the
user, `--purge`) after the review.

## Deleting your account

`/account/delete` is `longarm admin user remove <user> --purge` by the
user: certificates of all their devices and workers revoked, the purge
pushed to workers, the user, its panel account, sessions, sign-in mapping,
port links and join codes deleted, audited as `self/<user>`
(`users/remove`). It accepts only a session an identity provider's sign-in
opened (the provider's MAC'd mark) and only within 10 minutes of that
sign-in - a cookie MAC'd with the session records the time - so a browser
left signed in can't be used to delete an account; the form token is
bound to the session and the user, posts must be same-origin, and the
user name must be typed. Password logins, the app review sign-in and
admins (removed by another admin) are refused. Kept: the audit log, the
records of revoked nodes, and the hub's copy of the jobs the user's own
(now revoked) workers last reported - nothing deletes those by itself
(todo/security.md).

## End-to-end trust (the hub is not trusted with access)

**Security-mode rollout (#173, v1).** The hub records each user's
`legacy`, `shadow` or `e2e` mode (an absent mode is legacy), and reports it
with its `[security] stage` through `whoami` / `security status`.
See [usage](usage.md#security-modes-173) for config and upgrade commands.
These modes are **not enforced in v1**: they do not enable the manual
trust checks below or cut off any existing user. Enforcement comes with
the next release and will live on the machines, not on the hub.

The hub and admins may only move a user **up** (`legacy < shadow < e2e`),
at stage 1 or 2, or for pilot users at stage 0. A user's own
`Fleet.SetSecurityMode` call has the same restrictions; workers cannot
call it. Both it and admin mode updates are audited as
`users/security-mode`. Downgrades are refused with `FailedPrecondition`:
only the user (later, with the user key) or someone with local access to
the workers can authorize a downgrade. V1 exposes no such downgrade
path. Otherwise a compromised hub could remove the trust requirement it
is meant to be unable to bypass. Stage 2 applies `new_users` only when
creating users; it never upgrades existing accounts automatically.

**Automatic key exchange (hub protocol, v1).** A user's client/admin
certificate may publish its 32-byte public user key (`Fleet.PublishUserKey`).
The hub persists it as a discovery hint, not a trust root, and reports it
with the count of unexpired, open pairings in `Whoami`. No private key or
pairing secret is sent to or escrowed by the hub.

For a worker, `CreateWorkerCode` stores a pairing ID, user, public user key,
user tag and expiry in the one-use code's record; the response echoes
`pairing_id` so clients can detect support. The expiry must be in the future
and no later than the code's TTL plus one minute of clock slack. At join,
a matching pairing ID and 32-byte node proof attach the CSR's verified
trust node key, node ID, name, hostname and OS to the persistent node
record (`joined`). The join response carries the user key and tag back.
Missing or odd worker pairing fields fall back to ordinary enrollment:
automatic pairing is not an enrollment requirement in v1. A code
containing `#` is rejected without consuming it, with guidance to pass
the local secret as `--pair` instead.

For a device, `OfferDevicePairing` takes its node key from the authenticated
certificate, never the request, and records the caller's node ID, name and
user (`offered`, one hour). A new offer replaces that device's old offer;
retrying the same offer preserves its expiry and any completed exchange.
`ListTrustPairings` returns only the caller's user's records, even for
admins: requested IDs, or all unexpired `joined` / `offered` records.
`CompleteTrustPairing` checks the endorsement's signature with its own
public user key and matches the pairing's node key, ID, kind, name and
user. Worker endorsements must use the user key stored with the code;
device completions carry the public user key and user tag for the new
device to fetch. These checks are sanity checks, not hub-side proof of
possession of the pairing secret.

The hub saves the endorsement (`endorsed`) before pushing it to an online
worker. It repeats the push on every connect until the worker presents a
certificate carrying a valid endorsement of the paired identity and node
key by that user key (`installed`).
Endorsed records survive expiry and hub restarts; expired unfinished
pairings are removed by the maintenance sweep. A user may have at most 20
open exchanges, including unused paired worker codes; pairing RPCs are
rate-limited per user. If concurrent offers fill the budget during
enrollment, the worker still joins without a pairing. Steps are audited as
`trust/pairing-*`, without keys, tags or node proofs.

The pairing ID and the two MACs derive from a 100-bit local secret
(`internal/pki/pair.go`). Only the two endpoints can check the MACs: the
worker/device checks the user tag before pinning the user key, and the
endorsing device checks the node proof before signing. Substituting either
key therefore fails at an endpoint, not at the hub. An endorsement binds
the node key, ID, kind, user and name; the recipient checks its target
before installation. Withholding messages can deny pairing, not forge
trust. Leaking only a hub-side join code permits enrollment without an
endorsement; leaking both the code and local secret can permit an
attacker's worker to be endorsed. One use, expiry and the endpoint's
confirmation of the worker's name/host/OS limit that exposure.
Automatic exchange does not enable access enforcement or change an
existing user's security mode.

Everything above trusts the hub: its CA decides who a certificate belongs
to, so whoever holds the CA key - the hub's operators, an admin with access
to its host or storage, a thief of its database replica - can mint a
certificate for any name ("alice", an admin, a worker) and use it.
**End-to-end trust** removes that power: workers accept only devices that a
**user key** endorsed, and clients accept only workers a user key
endorsed. User keys never leave the users' devices; the hub only carries
the proof and can't produce one.

**How it works** (`internal/pki/trust.go`):

- Every node (worker, client device) has a long-lived Ed25519 **node key**
  (`<data>/trust/node.key`, `<config>/trust/node.key`), created at `join`.
- Its certificate carries an extension with the node key's signature over
  the certificate's TLS key (**binding** - the extension can't be moved to
  another certificate) and, once a user endorsed it, the **endorsement**:
  the user key's signature over the node key, the node's kind (`worker` or
  `device`), its name, the user and - for requests that carry it - the
  node's ID ("Node identity"). Nodes put it into their CSRs; the hub
  checks the binding and copies it unchanged into the certificate (join and
  every renewal).
- A worker with trusted users in `<data>/trust/trust.toml` checks every
  client certificate in the TLS handshake: endorsed by the pinned key of the
  certificate's user, as a device, under the certificate's node ID (an
  endorsement from before node IDs: under its name), not a denied node key. A client with `require_workers = true` checks workers the
  same way (its own user key and the users it added). Refusals are audited
  (`trust/denied`).
- With trusted users, the hub session's default `[hub] remote_jobs` is
  `"none"` (logs are users' data); set it explicitly to allow more.

**Setting it up**

**Automatic key exchange (#173, v1).** A first signed-in device creates a
user key if neither it nor the hub has one recorded, endorses itself and
publishes only the public key. The hub's recorded key is a discovery hint,
not authority. The `LAR1-...` recovery code encodes the 32-byte Ed25519 seed
with a checksum; it is as sensitive as the secret key, is printed once
(again with `longarm trust show --recovery`) and is never escrowed at the
hub. `longarm trust recover <code>` imports it without replacing a
different local key.

`worker add` makes a 100-bit local secret and sends the hub only a derived
pairing ID and MACs. The printed `longarmd join ... --pair <secret>` passes
the secret locally; new workers also split `CODE#secret` before contacting
the hub. A worker checks the user's key tag before saving
`<data>/trust/pinned-user`. This is deliberately **not** a `trust.toml`
entry: automatic pairing must not enable worker enforcement in v1.
The originating device checks the worker's node-key proof, requested
name and expiry, then endorses its node key and ID. The worker installs
the endorsement only for its pinned user, certificate name and node
key/ID, and renews its certificate.

A second device uses its own secret and node-key proof. An existing device
holding the user key runs `longarm device approve <secret>`, checks the
proof and account, and asks for confirmation of the displayed name,
hostname and OS (`--yes` skips the question). Those display fields are
hub-reported, not independent identity evidence. The new device checks
the returned user-key tag and endorsement before installing and pinning
its own user in its client policy. The secret user key is not transferred.
The client accepts the hub's shorter one-hour offer expiry within its local
deadline; the user-key tag authenticates that expiry. An extended, expired,
missing or invalid expiry is refused.

Substituting a user key fails the tag; substituting a node key fails the
proof. Two different node keys reported for one pairing are not endorsed
and produce a leaked-code warning. Endorsements bind the node ID and key;
worker installation also checks the certificate name. A hub can withhold
pairings, but cannot forge their MACs. Leaking only the hub's join code
does not yield an endorsement; leaking the **whole command/secret** can
endorse an attacker's worker. Single use, expiry, the "endorsed your worker"
notice and local `trust deny-node` limit that risk. Keep copied commands
and recovery codes out of logs and shared shell history.

All automatic-pairing failures warn and audit locally as
`trust/pair-failed`; unsupported hubs fall back to ordinary enrollment.
V1 does not turn on `require_workers`, worker trusted-user enforcement,
or security-mode enforcement, and does not cut off existing users.
Pending local pairing secrets are retained until expiry plus 30 days
(completed worker pairings are removed). Manual setup remains available:

```sh
# alice's laptop: a user key, this device endorsed (the certificate is renewed to carry it)
longarm trust init                        # prints alice's user key line
# every worker alice may use (its owner):
longarmd trust add-user <alice's user key line>
# alice's workers, so her clients can verify them:
longarmd trust request                    # on the worker
longarm trust endorse <request>           # on alice's laptop
longarmd trust accept <endorsement>       # on the worker (renewed within seconds)
longarm trust require on                  # on alice's devices, once her workers are endorsed
# alice's second device: longarm trust request there, longarm trust endorse <it> on the
# laptop, longarm trust accept <endorsement> there (or move the user key: export-key / import-key)
```

**A worker insiders should stay out of** combines it with the worker-side
access policy and an audit copy off the machine:

```toml
# <data>/longarmd.toml
[access]
owners = ["alice"]          # names alone are the hub's word; trust.toml makes them alice's key
admins = "none"
hub_job_details = false     # no command lines to the hub
[audit]
webhook = "https://audit.example.com/ingest"   # or syslog / file: a copy the hub can't touch
```

plus `longarmd trust add-user <alice's key>` (trust.toml) and per-user
isolation if other users share the machine.

**What it protects against**

| Who | Without | With end-to-end trust |
|---|---|---|
| hub admin with an admin certificate | exec, files, sessions, forwards on every worker | refused by workers that don't trust the admin's own user key |
| anyone holding the CA key (hub operator, stolen replica) | mint "alice" or a worker and use it | minted certificates carry no endorsement: refused; a minted worker is refused by clients that require trust |
| the hub's relay / a network position plus the CA key | impersonate a worker to clients (MITM) | the client refuses the unendorsed certificate |
| the hub session (panel, `longarm admin logs/kill/run`) | control by default | none by default |

**What it does not change**

- The hub can still **deny**: revoke certificates, disable users, refuse
  to renew. It can't grant.
- The hub still sees **metadata**: which nodes exist and are online, load,
  job ids and states, audit lines (combine with the worker's `[access]
  hub_job_details = false` to drop command lines) and the endpoints it
  relays.
- Teams come from the hub: a job shared with `--share team` can be read by
  whoever the hub puts into the owner's team - among the users the worker
  trusts. Don't share with a team when that matters.
- A worker's local administrators see everything on their machine; a
  user's devices hold that user's key.
- Toolchain profiles (a fixed set of tools) and signed self-updates (the
  release key is not the hub's) still come through the hub.
- A lost or leaked **user key**: create a new one (`longarm trust init` on a
  device without one), re-endorse your devices and workers, and have the
  owners replace it (`longarmd trust add-user` replaces a user's key). A
  lost device: `longarmd trust deny-node <its node key>` on the workers, and
  revoke it on the hub.
- A hub too old to copy the extension issues certificates without it: peers
  that require trust refuse them (fail closed).

## Diagnostic bundles

`longarmd diag` / `longarm diag` (docs/usage.md "Bug reports /
diagnostics") collect logs and state with names replaced by fleet-wide
pseudonyms and secrets removed; private keys, token files, the audit log
and job command lines / output are left out unless the user adds the last
two explicitly. The zip is written locally first; nothing leaves the
machine without `--upload` (and a confirmation, or `--yes`).

An uploaded bundle can be read by **the hub's admins** (`longarm admin diag
ls|get`; admin role only - clients and workers may upload but not list or
download, not even their own) and by **whoever has read access to the blob
container** (Storage Blob Data Reader/Contributor, the account's owners).
Like everything else on the hub, admins are insiders here: a worker's
`[access]` policy limits what they may *do* on the worker, not what a user
chooses to send them. Pseudonyms are keyed with the fleet's CA, so anyone
holding the CA certificate (every node) can test a guessed name against
them. Retention is the storage account's lifecycle policy: deploy/azure
deletes bundles 30 days after the upload; a `file://` store keeps them
until the operator deletes them. The hub logs uploads (report id, size,
uploader pseudonym) and downloads (report id, admin), never the content.

## Operations

- **Turning it on for an existing fleet**: add the users on the hub
  (`longarm admin user add ...`; existing client certificates keep working
  and act as the user of their name), then switch workers one by one to
  per-user isolation: stop longarmd, reinstall the service as LocalSystem /
  root with `--isolation per-user` (or set `[isolation] mode = "per-user"`
  and change the service account), start it. Jobs from shared mode stay
  visible to admins (legacy space) until GC removes them.
- **Data dir on Linux**: every parent of the users dir must be traversable
  by the accounts (`o+x`): `/var/lib/longarmd` (root's default data dir and
  the deb's per-user unit's) is; `~root/.longarm` is not - `longarmd service
  install --isolation per-user` refuses it (with `--data-dir`) and longarmd
  refuses to start on it, both naming the blocking directory. Without
  `--data-dir`, the install uses `/var/lib/longarmd` and copies an
  enrollment an older longarmd left in `~root/.longarm` (root's passwd home,
  not `$HOME`; copies 0600, dirs 0700; a source not owned by root or
  writable by group/others is refused; remove the old copy afterwards). On
  Windows the per-user default is `C:\ProgramData\Longarm\longarmd`, created
  with a protected DACL (SYSTEM and Administrators) - ProgramData's
  inherited ACL would let every local user read the node key. Any local
  user may pre-create it, so an existing one owned by another account is
  refused, and one with an inherited or open ACL is locked down again
  before anything is written to it. See docs/usage.md "Data directory".
- **cgroups** (Linux): longarmd creates `/sys/fs/cgroup/longarm`; with
  systemd you may prefer `Delegate=yes` and `[isolation] cgroup_root`
  inside the unit's cgroup. Without cgroup v2, jobs run in process groups
  (no memory/CPU limits, escaped processes survive a kill) and longarmd
  warns.
- **Removing a user**: `longarm admin user remove alice --purge`. Workers
  that are offline purge when they reconnect (the purge list is part of the
  policy). `longarmd leave --purge` and uninstalling a per-user worker
  delete all `la-*` accounts it created.
- **Upgrading: forward targets (breaking).** Since `[forward] targets`
  exists (the release with port links), forwards - `longarm forward`, ssh
  `-L`/`-D` through the built-in sshd, port links - reach only the worker's
  own loopback ports by default, for every caller including admins. Shared
  workers used to forward to any host:port they could reach; a deployment
  relying on that (forwards to LAN hosts) needs `[forward] targets = "any"`
  in longarmd.toml after the upgrade. longarmd logs a warning naming that
  setting the first time it refuses a non-loopback target. See
  [CHANGELOG.md](../CHANGELOG.md#upgrading).

## Telemetry

A hub with an Application Insights connection string collects telemetry
from itself and its nodes ([docs/telemetry.md](docs/telemetry.md)). In the
terms of this threat model: the data leaves the fleet (to whoever can read
the Application Insights resource), so it is scrubbed on the node before it
is queued and again on the hub - no command lines, environment, job output,
addresses or names in clear (names become keyed hashes salted with the
fleet's CA). The hub is an insider: it can turn telemetry on for the fleet,
but not for a machine whose owner turned it off (`[telemetry] enabled =
false` in longarmd.toml, `longarm telemetry off`, `LONGARM_TELEMETRY=0`) -
the worker's local policy wins, like `[access]`. Telemetry items of a user
never reach other users: they go node → hub → Application Insights only.

## Level 3 outlook

Untrusted users need more than accounts: a job per container or micro-VM
(Windows: Hyper-V isolated containers / sandboxes; Linux: user + network +
mount + PID namespaces, gVisor or Firecracker), per-job network policy
(loopback and LAN isolation, egress rules), per-user disk quotas, and an
image-based toolchain. Longarm's job model (shim per job, user helper,
per-user data spaces, hub-side policy) is the place to plug that in: the
shim would start the workload in a sandbox instead of a Job Object /
cgroup, and the user helper would run inside the user's sandbox.
