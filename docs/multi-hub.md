# Several hubs on one client

Status: the CLI (`longarm hub`, `--hub`, `<worker>@<hub>`, `ls
--all-hubs`), the tray and the phone app are implemented; workers are not.
Follow-ups: todo/multi-hub.md.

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
CA: they are refused with an error saying so. A worker (longarmd) serving
two hubs: section 6.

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

## 6. Workers (not planned for v1)

A machine can already run a second `longarmd` for another hub by hand: a
service of another name (`longarmd service --name longarmd-work`), its own
`--data-dir` and another `--listen` port (the admin worker does the same
with `longarmd-admin` and 127.0.0.1:7702). With shared isolation (the
default) both run their jobs as the same OS user - the same files and
credentials, which is what one person with two hubs wants. What a
supported setup needs first, see todo/multi-hub.md:

- **updates**: both services run one installed copy; two hubs on
  different versions or channels would update it back and forth;
- **toolchains** are installed machine-wide: two hubs' profiles disagree;
- **remote desktop**: the virtual display and audio drivers are per
  machine;
- **per-user isolation**: OS accounts are `la-<user>`; two hubs run by
  different people may both have a `bob`, who must not share an account
  (another `[isolation] account_prefix` for the second worker);
- the tray manages one worker of this machine.
