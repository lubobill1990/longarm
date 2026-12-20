# The Longarm phone app (design)

An iOS and Android app for the owner of Longarm workers: list your machines,
attach to their terminal sessions, see and use their desktops. TestFlight
(and a sideloaded APK) first; your own machines only.

## Decisions (2026-11-28)

- **Your own machines only.** The app lists the workers whose owner you are
  (`NodeInfo.owner` = `Whoami.user`); shared fleet workers and other
  people's are not shown. The worker side already allows only the owner a
  desktop (docs/remote-desktop.md).
- **Distribution: TestFlight first** (the maintainer's Apple Developer
  team; the app ID in the tree is a placeholder, `dev.longarm.app` - a
  release sets its own), an
  APK for Android. The App Store and Google Play later, if at all.
- **The Go core in the app, not a rewrite.** Everything hard - the hub
  sign-in and certificates, longnet (QUIC, NAT traversal, the hub relay),
  the gRPC protocol - is Go already; gomobile binds it (`mobile/core`). A
  phone runs no daemons (iOS allows no child processes), so the core runs
  in the app's process: `internal/mobile` does what `longarm daemon` and
  the tray do on a computer, as a library.
- **The UI: the web frontend in a Capacitor shell** for the machine list
  and terminals (React + xterm.js, as the tray), served to the WebView by
  the core on 127.0.0.1 with a per-start token.
- **The remote desktop: native**, not in the WebView: VideoToolbox into an
  `AVSampleBufferDisplayLayer` (iOS) and MediaCodec into a `SurfaceView`
  (Android) - hardware decoding, the lowest latency, native gestures, the
  hardware keyboard and the iPad pointer. The core hands the native view
  H.264 access units and the cursor through a gomobile callback and takes
  its input; it decodes nothing. Nothing changes on workers
  (`RemoteDesktop.Stream` as the desktop viewer uses it).

## Architecture

```
┌──────────────── the app (Capacitor: Swift / Kotlin shell) ────────────────┐
│ WebView: machines, sessions, terminal (xterm.js)                          │
│     │ http + ws://127.0.0.1:<port> (X-Longarm-Token / ?t=)                │
│ native desktop view ◄── frames, cursor ──┐                                 │
│                    ── touch, keys ──────►│                                 │
│ Go core (gomobile: longarm.aar / Longarm.xcframework):                     │
│   internal/mobile (API, sign-in, connections), client, hubclient, termws  │
└────────────────────────────┬───────────────────────────────────────────────┘
                             │ mTLS: QUIC (longnet) direct or via the hub relay, TCP
                  the hub (machine list) · workers' longarmd (sessions, desktop)
```

- **Sign-in**: `signin.SignIn` with the browser pairing (the tray's flow):
  the app shows the hub's link and a code, you sign in with your Microsoft
  account and approve; the phone gets a device certificate of its own,
  kept in the app's private storage (later: the key in the Keychain /
  Keystore).
- **The UI** is the web frontend's `/m` shell (web/src/mobile, embedded
  as internal/webui): the tray's machine cards (metrics, state, versions;
  charts from the samples the page has seen), a machine's sessions with
  "New terminal" (the worker's shell; Claude Code / Copilot CLI with the
  worker's own sign-in), the terminal (TerminalView): one finger scrolls (a mouse
  wheel: wheel reports at the finger's cell while the program asks for the
  mouse, else the scrollback), a tap is a click for a program that asked for the mouse (Claude Code,
  Copilot CLI: SGR reports) - it doesn't bring up the keyboard: the key
  bar's keyboard button does; the phone's keyboard types straight into the
  terminal through an invisible input (xterm's own
  input doubles letters with Android keyboards); a toolbar (Esc, Tab, Ctrl,
  arrows, Ctrl+C, paste, compose a text and send it whole), the app's own
  keyboard (F1-F12, Ins / Del, Home / End, PgUp / PgDn, Ctrl / Shift / Alt).
  The machine list shows each machine's latest numbers (CPU, memory,
  disk, network, agents) with Terminal and Desktop on the card - no
  charts: the phone asks only while the app is open.
  The look: areas are colours, not lines - raised surfaces on the page,
  filled buttons (icons round, words rounded rectangles), no borders; the
  WKWebView's form row over the keyboard is removed (iOS). Back from
  another app the lists say they reconnect rather than show an error.
  Your own keys at the end of the toolbar: + adds one - modifiers and a
  key (Ctrl+R, F5, Ctrl+Shift+T) - for the terminal and the desktop alike,
  kept by the core (prefs "shortcuts"; web/src/mobile/Shortcuts.tsx).
  The font size (9-20, 12 by default; one for every terminal, kept by the
  core as the theme): Aa in the terminal's bar, or pinch the terminal (the
  size shows while the fingers move, set when they go: one resize).
  The terminal: its cursor shows from the start (xterm draws it once it
  had the focus, which a phone's never has); a flick goes on, slowing;
  scrolled up, a round ↓ goes back to the latest output; the session hears
  a new size once it settles (compose and your keys float over the
  terminal: no resize - each redraws a full-screen program); keys typed
  while it reconnects wait and go then, and it reconnects at once when the
  network or the app comes back; typing sets the session's size to the
  phone's again (a computer attached to the same session may have made it
  its own width - Claude Code then laid its input out for that one and it
  ran off the phone's screen). Compose: Insert (the text) or Send ↵ (and
  Enter). A modifier: a tap for the next key, a double tap locks it.
  Another terminal from a terminal: its title (▾) opens Terminals - the
  ones used lately, then every machine online with its sessions and New
  terminal (the switch replaces the page: Back goes where it went); a
  swipe along the header goes along the terminals opened, in the order
  they were (8 at most; dots under the title: which one) - to the left
  the next, to the right the one before, round at either end. Kept: a
  terminal left stays connected, hidden, 5 minutes (4 at most, the one
  left longest ago goes first) - back at once, scrolled where it was; a
  green dot in Terminals. The connection's time and data are in the ⋯
  menu only (numbers moving under the title were a distraction). A
  machine's sessions are kept on the page once loaded: shown at once
  the next time while they refresh.
  The terminal's ⋯: its name (a title the worker keeps - Sessions.SetTitle,
  a file in the session's directory; shown on the phone, in the tray's
  sessions list; the session's name stays its address), the font size,
  the connection (time; down and up, each its total and rate), how long a terminal left
  stays connected (Off / 1 / 5 / 15 min; prefs termKeep), Copy text (the
  screen and scrollback as selectable text - the phone's own handles and
  Copy - or Copy screen / Copy all at once), Stop.
  The machine page: the start tiles (Desktop, New terminal, Claude Code,
  Copilot CLI), the agents running there, an offline machine said so.
  A theme switch (the phone's, light, dark) colours the terminal too; the
  core keeps it (`/mapi/prefs`: the page's own storage has a new origin, a
  new port, at every start). No zoom: iOS zooms in on a field under 16 px
  and stays so. Routes are the URL's hash: the back gesture works.
- **API** (`internal/mobile`, the token as a cookie the page's URL set):
  `GET /mapi/status`, `POST|GET /mapi/signin`, `POST /mapi/signout`,
  `GET /mapi/machines` (the user's workers' NodeInfo), `GET|PUT /mapi/prefs`,
  `GET /mapi/hubs`, `POST /mapi/hubs/select|add` (below), and the longarm
  daemon's session routes at the same paths -
  `/local/longarm/v1/workers/{w}/sessions` (list, start), `.../{name}`,
  `.../{name}/stop`, `.../{name}/attach` (WebSocket, internal/termws) - so
  web/src/api/sessions.ts serves both.
- **Several hubs** (docs/multi-hub.md): the phone signs in to more than
  one hub - a company's and your own - with the computer's layout below its
  config dir (the dir itself is the hub `default`, the others
  `hubs/<name>`, internal/client hubs.go) and one connection per hub, all
  kept until the app goes to the background. The app shows one, the
  selected hub (`current-hub` in the config dir): machines, sessions,
  terminals and desktops are of that hub; a desktop stays on the hub it
  was opened on. With two or more, a Hub list on the machines page
  switches (`POST /mapi/hubs/select {name}`) and offers "Add a hub…"; with
  one, "Add a hub" sits in the footer. Adding is a sign-in (`POST
  /mapi/signin {hub, hubName}`) under a name of the phone's (`work`): the
  hub is created, and selected once signed in. Signing out of a hub other
  than `default` forgets it altogether (`POST /mapi/signout`, the selected
  hub or `{hubName}`).
- **The desktop** is native: the page links to
  `longarm-native://desktop?worker=W` (only when the app's URL says
  `desktop=1`), which the LongarmCore plugin catches (`shouldOverrideLoad`)
  and opens the viewer - Android `DesktopActivity` (MediaCodec into a
  TextureView), iOS `DesktopViewController` (Annex B rewritten as AVCC
  sample buffers for an AVSampleBufferDisplayLayer). Both use
  `core.OpenDesktop` (internal/mobile/desktop.go: RemoteDesktop.Stream,
  H.264 only, acks for flow control, a new stream after a session
  switch; a new stream by itself when the connection goes - the phone
  locked, another network). Two touch modes (the bar's first tab, kept):
  the trackpad - drag moves the pointer, tap clicks, two-finger tap
  right-clicks, hold then drag drags (selects), a zoomed view follows the
  pointer near its edges - and direct touch - tap clicks where you touch,
  drag drags (selects), hold right-clicks; both: three fingers scroll (up /
  down and sideways, at the pointer, which stays: where one tapped last,
  what one works in), and so do two fingers put down side by side (within 30°
  of level) and moved up or down together - spread apart or pinched, they
  zoom; two fingers otherwise: pinch zooms around them, and zoomed in
  they move the view (not zoomed: they scroll). Four fingers, as on a
  Windows touchpad: sideways the next / previous screen (when there are
  several) or workspace (Win+Ctrl+arrow) - Screens or Workspaces in the
  settings, kept - up all windows (Win+Tab), down the desktop (Win+D).
  The viewer sends the swipe; the bar (DeskBar) decides. While the
  finger moves the pointer, the worker's (late) cursor positions are
  ignored - taking them made the pointer jump back.
  The bar along the bottom is a page of the core's (`#/desk/<worker>`,
  web/src/mobile/DeskBar.tsx) in a web view of the viewer's own, so its
  keyboard is the terminal's (KeyBar with a desktop target: named keys go
  as scan codes - `Desktop.Press`, internal/mobile/keys.go - text as
  Unicode; Win among the modifiers - a tap on one is for the next key, a
  double tap locks it; Ctrl+Alt+Del goes as the secure attention sequence,
  which Windows takes, not as keys). Dark whatever the app's theme. Four
  tabs: all windows and the desktop (by the worker's OS: Win+Tab / Win+D,
  Mission Control / F11, the overview / Super+D), the keyboard and
  actions; held sideways (the keyboard down) they are a column on the
  right and the picture keeps the height. Actions is a panel over the
  picture - a sheet from the bottom, sideways a drawer beside the column;
  the picture stays where it is (the page posts how much of the view lies
  over it, `over`) - with big buttons (Exit, Rotate, Switch screen with
  several, Floating window, Send file), touch or mouse pointer, and pages:
  Picture - quality (internal/rdesk/quality; "auto" by default, which
  follows the connection; kept), resolution and bandwidth, limits over
  the quality, the picture's lines and the stream's kbit/s at most, kept
  by the core (prefs `deskHeight`, `deskKbps`) and sent with every
  `DesktopQuality` (`max_height`, `max_kbps`; when the worker can
  `limits`; an open desktop gets a change at once - "stream size": the
  computer's own resolution is Screen's); Screen - the resolution (a
  virtual display while connected, when the worker can
  `virtual_display`: this phone's shape - its points ×2 - turning with it,
  or 1280×720 … 2560×1440; the page posts it to the core, POST
  `/mapi/desktop/vdisplay`, which sends the open desktop
  DesktopVirtualDisplay; the worker's driver also offers the size turned
  sideways, so a rotation is a mode change, not a restart), the displays,
  what four fingers sideways switch; Security - privacy mode, lock when
  leaving (what the worker can; remembered per hub and worker in
  mobile-prefs.json and sent with the next DesktopStart, so privacy mode is
  on before the first picture); System shortcuts by the worker's OS
  (Windows Ctrl+Alt+Del, Task Manager...; a Mac's Spotlight, Mission
  Control... - Win is Command there; what closes or locks something asks
  first; Windows refuses Win+L as injected keys, so Lock asks the worker
  to lock the session, `DesktopInput.lock`, POST `/mapi/desktop/lock`,
  when it can `lock`). Gestures, folded in Actions, lists what touch and
  the mouse pointer do; the viewer's note at the start is one line. A tap on the picture closes the panel; notes show over it, in
  the part of the picture that shows; Android's Back takes a page back,
  closes the panel or the keyboard, then asks before leaving. Messages go both ways: the page
  posts (WKScriptMessageHandler `longarmDesk`, the Android `LongarmDesk`
  interface), the viewer calls `window.longarmDesk` with the touch mode
  and the core's `Info` (DesktopInfo JSON). Top right, small: the
  stream's rate, its total and the time (the core's `Stats` every second;
  a tap adds frames per second and the quality); no close button over the
  picture. Floating window (an action): the picture alone in the system's
  picture-in-picture over other apps, the stream kept - Android's
  `enterPictureInPictureMode`, iOS's `AVPictureInPictureController` on the
  sample-buffer layer the frames already go to (the app's audio background
  mode keeps it running); its own controls bring the viewer back.
- The machines' list keeps its place: back from a machine or a terminal,
  and after the desktop viewer turned the phone sideways (the list as last
  seen shows at once, scrolled where it was). Android's Back goes to the
  page before; from the list it leaves the app.
- `go run ./internal/mobile/devserve -dir <config dir>` runs the core on a
  computer, for working on the UI. The core serves the built web UI:
  `go run ./build web` (in the repository root) before it, and before
  `gomobile bind` (the commands: `mobile/core/core.go`, mobile.yml) -
  without it the app shows only a placeholder page.

## Phases

| Phase | What | State |
|---|---|---|
| 0. Spike | the Go core bound for Android and iOS, its size, longnet and the relay on a phone, sign-in | done (2026-11-28): Android emulator - machines from the hub, terminal attach to a Windows worker; iOS simulator - the core starts, the page loads (mobile.yml). Android core 12 MB compressed / 35 MB installed (arm64). Left for a device: the browser sign-in, longnet on mobile data |
| 1. MVP | the app shell, machines, terminal with a key bar (Esc, Tab, Ctrl, Alt, arrows); TestFlight, APK | done (2026-11-28): machine cards with metrics, sessions, new terminal / Claude Code / Copilot CLI, the terminal with the key bar; TestFlight from main |
| 2. Desktop | the native viewer: touch modes (trackpad, direct), zoom, keyboard, options; mobile data: lower fps and bitrate | trackpad, zoom, keyboard, Esc / Win / Ctrl+Alt+Del done (2026-11-28; Android emulator end to end, iOS builds in CI); the rest: todo/mobile.md |
| 3. Polish | Face ID / fingerprint lock, notifications (APNs/FCM through the hub), sound | |
| This phone | an Android phone as a worker: pair with its own wireless debugging, join and start longarmd as the shell user, start at boot (docs/android.md "The app") | done (2026-12-18): the page, the core's API and the native side (WADB); the whole flow by hand on an API 35 emulator, the worker and its screen on a Mi 10S |

## TestFlight

`mobile.yml`'s `testflight` job (pushes to main, manual runs) builds the
core for devices (with the web UI the job `web` built without these
secrets: testflight only checks it, `go run ./build -check-web`), archives the app signed for the App Store and uploads it
to App Store Connect; TestFlight then offers it to the team's testers. It
runs once the repository has:

- variables `LONGARM_IOS_APP_ID` (the real app id; the tree has the
  placeholder `dev.longarm.app`) and `APPLE_TEAM_ID`;
- secrets `APPLE_IOS_DIST_P12` / `APPLE_IOS_DIST_P12_PASSWORD` (an Apple
  Distribution certificate and key), `APPLE_IOS_PROFILE` (an App Store
  provisioning profile for the app id), and `APPLE_NOTARY_*` (an App Store
  Connect API key that may upload: the macOS notarization one).

The version is the last tag's x.y.z, the build number the run number.
Without them the job says so and does nothing. The app record in App Store
Connect is created by hand once (the API can't).

## Google Play

`mobile.yml`'s `play` job (pushes to main, manual runs) builds the same
app as the `android` job - with longarmd for This phone - as a signed App
Bundle: the version is the last tag's x.y.z, the version code the run
number (as TestFlight's). It is signed with the **upload key**; Google
Play keeps the app signing key (Play App Signing, a key Google made) and
signs what it delivers with it. An APK for outside Play comes from Play
Console (App bundle explorer → the release → Signed, universal APK),
signed with that same key, so the two install over each other.

- secrets `ANDROID_UPLOAD_KEYSTORE` (the upload key's PKCS#12 file, base64),
  `ANDROID_UPLOAD_KEYSTORE_PASSWORD` (its store and key password) and
  `ANDROID_UPLOAD_KEY_ALIAS`: without them the job says so and does
  nothing. The key is kept offline by the maintainer; a lost or leaked one
  is replaced in Play Console (App signing → Request upload key reset).
- secret `PLAY_SERVICE_ACCOUNT_JSON`: a Google Cloud service account's key
  that Play Console's "Users and permissions" lets release this app; with
  it the bundle goes to the **internal testing** track
  (r0adkll/upload-google-play). Without it the bundle is only the run's
  artifact `longarm-android-play`: the first upload of an app is by hand
  anyway (the API can't create one).

Every `.so` in the bundle is checked for 16 KB page alignment (Play
refuses updates without it for targetSdk 35+ from 2027-02-01). The
release then moves on in Play Console: internal → production (an
organization account needs no closed test first), whose review uses the
hub's reviewer sign-in ([auth.review], docs/usage.md) and the demo worker.

## Notes

- `mobile/` is its own Go module (`longarm/mobile`): gomobile needs
  `golang.org/x/mobile`, which the main module does not.
- gomobile builds with cgo (the NDK, Xcode's clang): purego (gopsutil on
  darwin, internal/screen on Linux) needs it there; the rest of Longarm
  stays `CGO_ENABLED=0`.
- gomobile's iOS start-up makes the app bundle the working directory;
  Capacitor's router resolves the empty path against it and served the
  `public` directory itself (a white screen, "The file "public" couldn't
  be opened"): the LongarmCore plugin sets it back to `/` in `load()`. The
  framework also needs `-lresolv` (Go's DNS resolver; the plugin's
  Package.swift).
- iOS suspends an app soon after it leaves the screen: connections end;
  the app reconnects when it comes back (no background connection).
