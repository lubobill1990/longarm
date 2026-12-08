# Several hubs on one client

Status: the CLI (`longarm hub`, `--hub`, `<worker>@<hub>`, `ls
--all-hubs`), the tray, the phone app and worker instances (section 6)
are implemented. Follow-ups: todo/multi-hub.md. A build can have them
turned off (below).

## Turned off in a build

A distribution whose machines should only ever know their one hub builds
with the repository variable `LONGARM_MULTI_HUB=off` (`version.MultiHub`,
set by `-ldflags`; [ci-cd.md](ci-cd.md) 2.4). Then nothing creates a
second hub or a worker instance - the two places everything else follows
from:

- `client.AddHub` refuses: `longarm hub add`, `login` / `join --hub NEW`,
  the tray's `/trayapi/hubs/add` and the phone's `/mapi/hubs/add` and its
  sign-in to a new hub name fail with "this build of Longarm works with
  one hub".
- `longarmd --instance NAME` (`LONGARM_INSTANCE`, `instance add`) refuses;
  the primary worker is the only one.
- The tray's Account tab has no Hubs card (`multi_hub` false in
  `/trayapi/info`) and the phone app no "Add a hub" (`multiHub` false in
  `/mapi/status`).

With one hub, `--hub`, `<worker>@<hub>`, `ls --all-hubs` and the hub list
have only `default` to name, so they need no switch of their own. Hubs or
instances a machine already has (from a build with them on) are left as
they are.

## 1. Goal

One person often has more than one hub - a company's and their own, say -
with an account on each. Until now a client knew one hub: signing in to a
second one meant a second config dir and `LONGARM_CONFIG_DIR` by hand.

- A client (CLI, tray, phone) is signed in to several hubs at once, and
  **stays connected to all of them**: port forwards and remote desktops on
  one hub keep running while you work with another.
- Every command works with **one** hub: the current one, `--hub NAME`, or
  the hub a target names (`w1@work`). Nothing is ever guessed: a worker
  name that only another hub knows is an error that says where it is.
- Existing installs change nothing: the config dir they have is the hub
  named `default`, and a machine with one hub never sees any of this.

Between two hubs' workers, `cp` and `handoff` go through this machine
(section 4): the workers trust different CAs and never talk to each other.
Port links and worker-to-worker speed tests need both ends under one hub's
CA: they are refused with an error saying so. A machine that is a worker for
two hubs runs a worker instance for each (section 6).

## 2. Model: a hub is a config dir

Everything a client keeps about a hub already lives in its config dir:
`hub.toml`, the certificate (`tls/`), the trust keys, the tailnet node
state (`tsnet*`), the hub's cached worker list (`hub-cache.json`),
`workers.toml`, `known_hosts` and the address of its `longarm daemon`
(`daemon.addr`). So a hub *is* a config dir:

```
~/.config/longarm/                 hub "default" (LONGARM_CONFIG_DIR, as before)
~/.config/longarm/current-hub      the current hub's name (missing: default)
~/.config/longarm/hubs/work/       hub "work"
~/.config/longarm/hubs/home/       hub "home"
```

Hub names: lower-case letters, digits and dashes, up to 32 - no dots or
colons, so `w1@work` never reads as the ad-hoc target `certname@host:port`
(which always has a port), nor as a host name.

Each hub's `longarm daemon` runs on its own (one per config dir, as
before): two hubs in use means two daemons, each with its own tailnet node
and hub connection. Their state does not mix and none of the connection
code knows about other hubs. Everything Longarm starts for itself (the
daemon, ssh's `ProxyCommand`) already passes `--config-dir` with the hub's
dir.

## 3. Which hub a command uses

First match wins:

1. `--config-dir DIR`: that dir, as before (naming a hub besides is an
   error);
2. `--hub NAME`, or `LONGARM_HUB=NAME`;
3. a target `<worker>@<hub>`: its hub;
4. the current hub (`longarm hub use NAME`), else `default`.

`--hub` and a target naming different hubs is an error, and so are two
targets on different hubs (`speedtest w1@work w2@home`) - except the source
and target of `cp` and `handoff` (`cp w1@home:a w2@work:b`, `handoff --from
w1@home --to w2@work`): the command runs on the target's hub and opens the
source's session besides. An unknown hub is an
error listing the known ones - except for `login` and `join`, where
`--hub NEW` creates it.

### Targets `<worker>@<hub>`

`<hub>` must name a hub this machine knows; anything else after an `@` is
left alone (an ad-hoc `certname@host:port`, an e-mail). The suffix is
removed before the command runs, so the rest of the CLI only sees targets
of one hub. It is recognized where a worker (or a job) is named, never in
a command given to a worker:

| where | example |
|---|---|
| the first argument (not a command after `--`) | `exec w1@work -- make`, `attach w1@work`, `logs last@work` |
| every argument of `ls`, `ssh-config`, `speedtest` | `ls w1@work w2@work` |
| `<worker>@<hub>:<path>` in `put`, `get`, `sync`, `cp`, `link create` | `get w1@work:src/a.txt .` |
| `--on`, `--to`, `--from`, `--worker` | `run --on w1@work -- make` |

`exec w1 echo me@work` stays as it is: after the worker comes its command.

### A name another hub knows

`exec w9 -- x` on a hub without `w9`, when another hub's cached list (no
network) has one: `no worker named w9 ...; hub work has one: w9@work`. It
is not run there: the same command must never land on another company's
machine because a name happened to be free here.

## 4. Commands

```sh
longarm hub ls [--json]                      # * = current; address or "(not signed in)"
longarm hub add work                         # an empty hub
longarm --hub work login work.example.com    # sign in there (login --hub NEW creates it too)
longarm hub use work                         # the current hub from now on
longarm hub rm work                          # after longarm --hub work leave; stops its daemon
longarm ls --all-hubs                        # every signed-in hub, one after the other
longarm ls -A --json                         # {"default": {...}, "work": {...}}
```

`ssh-config` on a hub other than `default` writes `Host longarm-w1.work`:
two hubs may both have a `w1`.

**Between two hubs.** `longarm cp w1@home:out w2@work:in/` streams every
file from the source worker's file service into the target's, through this
machine, a chunk at a time: nothing is kept here, the target verifies the
sha256, and a file that broke off resumes from the target's `<file>.lapart`
when its prefix matches the source's. `longarm handoff --from w1@home --to
w2@work` moves the session as between one hub's workers, except that the
target never pulls the commits from the source directly: they are relayed
through this machine ("the workers are on two hubs"), or go through the
git remote with `--via remote`. The source's ownership is checked against
its own hub's worker list.

**MCP.** The MCP server (`longarm mcp`) works with the hub it was started
for (`longarm --hub work mcp`). A tool call naming a worker `w1@home` (also
`auto@home`, `--on`'s `on`, a link `target` `w1@home:8080`) runs on that
hub: the server opens a session for it on first use and keeps it. The
workers a call answers with are named `<worker>@<hub>` again, so a follow-
up call goes to the same hub. `fleet_hubs` lists the hubs; forwards are
hosted by that hub's own daemon; `fleet_ui_open` refuses another hub (the
tray shows its current one). One call, one hub.

## 5. Tray and phone

**Tray (implemented).** One tray, as before (one instance), showing
longarm's current hub - the same `longarm hub use` sets, so the tray and
the CLI agree. The default hub is this machine's: its client and its
worker (and admin worker) sign in there. Any other hub has the client
only: its sign-in, Account tab and sign-out leave the worker alone.

- The title bar has a hub list once there are two hubs
  (`/trayapi/hubs`, `/trayapi/hubs/use`). Switching changes the window:
  the workers, jobs, forwards, account and web panel shown, and the
  terminals and desktops it opens (`longarm --config-dir <hub dir> ...`).
- The Account tab's "Add another hub…" names a hub and its address and
  starts this device's sign-in there (`/trayapi/hubs/add`); the new hub is
  shown at once.
- Every signed-in hub's daemon is started with the tray and keeps running
  whichever hub is shown: the controller follows each of them (its own
  notification rules) and starts a daemon that isn't running. The icon and
  tooltip are the shown hub's; notifications come from every hub, those
  of a hub not shown with its name ("work: w1 is offline"). On a switch
  the shown hub's rules start afresh, so nothing old is announced.
- The Account tab of a hub other than the machine's has "Remove this
  hub…" (`/trayapi/hubs/remove`): this device leaves it (`longarm leave`
  there revokes its sign-in), its daemon stops, its config dir goes and
  the default hub is shown.
- Quit stops every hub's daemon. "Send jobs" (a role change) acts on the
  default hub: it is this machine's.

**Phone app (implemented).** The core (`internal/mobile`) uses the same
layout below its config dir and one hub connection per hub it uses. It
shows the selected hub (`current-hub` in that dir; the phone has no CLI to
share it with): `/mapi/hubs` lists, `/mapi/hubs/select` and `/add` select
and add, the machines, sessions, terminals and desktops are the selected
hub's (a desktop stays on the hub it was opened on). The machines page has
a Hub list once there are two hubs, with "Add a hub…": a sign-in under a
name of the phone's, selected when done; signing out of a hub other than
`default` forgets it. docs/mobile.md "Several hubs".

## 6. Worker instances: several workers on one machine (implemented)

A machine can serve several hubs - or several accounts of one hub - by
running a worker **instance** for each. The worker installers set up is
the *primary*; an instance has a name, and every `longarmd` command takes
`--instance NAME` (env `LONGARM_INSTANCE`):

```sh
longarmd instance add work                        # its data dir and longarmd.toml
longarmd --instance work login work.example.com   # sign it in: its own hub, always named
longarmd --instance work service install          # or session-mode install (Windows)
longarmd --instance work status
longarmd instance ls [--json]                     # hub, port, how it runs, data dir
longarmd instance rm work                         # after leave and uninstall
```

The daemon already keyed everything by its data dir: the lock, the local
API pipe or socket, tsnet state, certificates, jobs. What an instance
derives from its name:

| | primary | instance `NAME` |
|---|---|---|
| data dir | `~/.longarm`, `C:\ProgramData\Longarm\longarmd`, `/var/lib/longarmd` | the same + `-NAME`; `LONGARM_DATA_DIR` (the MSI sets it machine-wide for the primary) does not count, only `--data-dir` |
| service / session task | `longarmd` / `LongarmWorker-<sid>` | `longarmd-NAME` / `LongarmWorker-<sid>-NAME` |
| listen | 127.0.0.1:7701 | the first free port from 7703 (7702: the admin worker) |
| worker name at sign-in | the host name | `<host>-NAME` - names are per hub, two instances on one hub need two |
| sign-in hub when none is given | `hub.toml`, the MSI's, the build's | none: the hub is always named (the installer's is the primary's) |
| self-update, toolchains | yes | no: it restarts when the primary updated the binary |
| per-user account prefix | `la-` | `la<first 4 of NAME>-`, and it must differ from every other worker's |

**`longarmd.toml`.** On first use (`run`, `join`, `login`, `service
install`, `session-mode install`) an instance's `longarmd.toml` gets what
it doesn't say yet: `instance = "NAME"` (so a worker started with only
`--data-dir` - a service unit, the session host - knows it is one), its
`listen`, `[update] disabled = true` + `follow_binary = true`,
`[toolchain] disabled = true` and `[isolation] account_prefix`. Under
per-user isolation without a prefix of its own it refuses to start.

**The registry** (`instances.json`: `C:\ProgramData\Longarm\` or
`/var/lib/longarm/` for root, LocalSystem and elevated administrators,
else `~/.longarm-instances.json`) keeps ports and prefixes apart and tells
installers what to restart or remove.

**Updates.** Only the primary updates the one installed binary; two hubs
on different versions or channels would otherwise replace it back and
forth. An instance checks the binary every minute
(`[update] follow_binary`) and restarts once it changed and stayed so;
jobs keep running in their shims. Its hub can't update it (`longarm
worker update` says self-update is off) - update the primary, or the
package. The design first also refused self-update targets older than the
binary on disk; with only the primary updating there is nothing to flip,
and the hub's rollbacks to an older version must keep working.

**Toolchains** install into machine-wide places: off on instances, and a
machine-wide lock (`toolchain.lock` next to the registry) keeps two
workers from installing at once - the one that finds it busy waits and
tries again.

**Per-user isolation.** Each instance's accounts have its own prefix, so
`bob` of one hub and `bob` of another never share an OS account. The
loopback rules (Linux, nftables) stay one table, `inet longarm`: they keep
their tags in the conntrack mark, which a table per instance would clear
for the others. Each per-user worker records its accounts in
`/run/longarm/loopguard/owner-<instance>.json` and applies the union - so
one instance's accounts are also kept from another's.

**Installers.** The MSI upgrade restarts instance services (they are in
the machine's registry) and every worker task of each user it stopped -
`LongarmWorker-<sid>` and each `LongarmWorker-<sid>-<instance>`, found by
name in Task Scheduler (a session-mode instance is recorded in the user's
own registry, which the installer doesn't read). The deb/rpm `postinst` restarts instance
services and `prerm` stops them, leaves their hubs and removes their
units (`longarmd instance units`, plumbing). Instance system dirs below
ProgramData or /var/lib are created locked down like the system data dir.

**Security.** Instances under one OS account share it: its files and
credentials (git, gh, `~/.claude`), and each other's data dirs - a job
from one hub can read the other instance's node key. That is fine for one
person's two hubs or accounts. To keep them apart, run the instances as
different OS accounts (`service install --user`), or with per-user
isolation.

**Machine-wide, shared as they are:** the remote-desktop service, the
virtual display and audio drivers, and the Longarm Update service (it
installs from the hub the MSI recorded). The tray shows the primary
worker. Both: todo/multi-hub.md.
