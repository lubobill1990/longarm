# Android workers

An Android phone can be a Longarm worker: install and test your apps on it
from any machine with `longarm` - `longarm put` an APK, `longarm exec ...
pm install`, `am start`, logcat, screenshots - and see and use its screen
with `longarm desktop`, instead of a USB cable or `adb connect` on the same
network.

## How it runs: as adb's shell user

longarmd is the Linux build for `GOOS=android` (`go run ./build -os
android -arch arm64`). It runs as the shell user (uid 2000), the user
`adb shell` gives you, because that user may do what testing an app
needs and an app may not:

| | shell user | an app's process |
|---|---|---|
| `pm install` without asking | yes | no (the installer asks the person at the phone) |
| `am start`, `am instrument`, logcat, `dumpsys` | yes | own app only |
| the screen (`screenrecord`) | yes | MediaProjection, the person at the phone agrees each time |
| touches and keys | uhid, `input` | an accessibility service |

A shell-user process is started by adbd: from a computer over USB or
`adb connect`, or by the phone itself over wireless debugging (Android
11+; how Shizuku starts its server). It keeps running when adb
disconnects, until the phone restarts.

It runs with shared isolation as the shell user (no other accounts to
run jobs as), its data in `$HOME/.longarm` (set `HOME`, e.g.
`/data/local/tmp/longarm`; `/data/local/tmp` is the shell user's).

## The app: This phone

On Android 12 and later the phone app (docs/mobile.md) makes the phone a
worker without a computer: a "This phone" card over the machines opens
`#/phone` (web/src/mobile/Phone.tsx):

1. **Pair** with the phone's own wireless debugging, once: the app opens
   Developer options, you tap "Pair device with pairing code", and type
   the code into the app's notification (the dialog lives in Settings, so
   an inline reply takes it). The app's adb key stays in the Android
   Keystore. Android forgets the pairing only when you remove "Longarm"
   from Wireless debugging's paired devices.
2. **Join and start**: the core makes a worker join code of the signed-in
   hub (what `longarm worker add` does: owned by you, `os=android`), and
   the app connects to the local adbd and runs, as the shell user, a
   script of the core's (`internal/mobile/phone.go`): `longarmd join`,
   then `setsid nohup longarmd run`, detached from the adb session. The
   binary is the APK's: `liblongarmd.so` in the app's native library
   dir (extracted: `useLegacyPackaging`), which the shell user may run;
   its data is in `/data/local/tmp/longarm`.

The first start also grants the app `WRITE_SECURE_SETTINGS` (a
development permission the shell user may grant), so from then on the app
turns wireless debugging on for an operation itself, and off after if you
want it off (the worker keeps running: it is detached). That makes
**Start when the phone starts** possible: a restart ends the worker, and
the boot receiver schedules a job (`StartJob`) that runs once the phone
is on Wi-Fi - a receiver gets 60 s, too little to wait for Wi-Fi. Stop,
Restart and Remove (`longarmd leave --purge`, longarmd stopped first) go
the same way. The phone must be on Wi-Fi for wireless debugging; tick
"Always allow on this network" when Android asks, or it asks again each
time the app turns wireless debugging on.

Turned off and on, adbd listens on a new port, but mDNS keeps naming the
old one for minutes (the same service name; WADB reports a name once).
When the named port refuses, the app tries the loopback ports that
listen in Linux's ephemeral range (adbd binds one of those; WADB checks
it is the local adbd) - a second or two. The native side is
`mobile/app/android/.../PhoneWorker.java` ([WADB](https://github.com/trinadhthatakula/WADB):
pairing with SPAKE2, TLS to adbd); it reports each step to the core
(`core.PhoneEvent`), which the page asks (`GET /mapi/phone`).

Before Android 12 (no TLS exporter for the pairing), the page shows the
adb command instead.

**Xiaomi (MIUI/HyperOS):** `pm install` of an app new to the phone fails
with INSTALL_FAILED_USER_RESTRICTED - from the shell user too - until
Developer options → "Install via USB" is on (it wants a Mi account).
Updates of installed apps go through either way.

## Starting one by hand

```sh
go run ./build -os android -arch arm64 -skip-web longarmd
adb push bin/android-arm64/longarmd /data/local/tmp/longarm/longarmd
adb shell chmod 755 /data/local/tmp/longarm/longarmd
longarm worker add pixel7          # prints a longarmd join command
adb shell 'cd /data/local/tmp/longarm && HOME=$PWD ./longarmd join <hub> <code> --ca-fingerprint <fp> --name pixel7 --pair <secret>'
adb shell 'cd /data/local/tmp/longarm && HOME=$PWD nohup ./longarmd run > longarmd.log 2>&1 &'
```

Then from anywhere:

```sh
longarm put app-debug.apk pixel7:/data/local/tmp/app.apk
longarm exec pixel7 -- pm install -r /data/local/tmp/app.apk
longarm exec pixel7 -- am start -n com.example/.MainActivity
longarm desktop pixel7            # its screen; --screenshot shot.png for a picture
```

## What Android changes

- **DNS.** Android has no `/etc/resolv.conf` (its resolver is netd, behind
  bionic's libc), so Go's resolver would ask `[::1]:53`. Without the file
  longarmd asks public DNS servers (internal/platform/dns_android.go).
- **The remote desktop** (docs/remote-desktop.md, "Android"): H.264 from
  `screenrecord`, a uhid touchscreen, keys through `input`. ASCII text
  only (`input text`); the right mouse button is Back, the middle Home.
  The touchscreen covers the panel: a display set smaller than the panel
  (`wm size`, a phone's "screen resolution" setting) is mapped onto it
  scaled and centred, as Android shows it.
- **No OpenH264** (it is the Linux software encoder, loaded with purego,
  which needs cgo on Android): the phone's encoder does it.

## Tests

`e2e/android_test.go` runs against a phone: `LONGARM_E2E_ANDROID=<adb
serial> go test ./e2e -run TestAndroidWorker`. It runs longarmd on the
phone behind `adb forward` and the client here: commands, an APK
installed, the remote desktop's picture against the phone's own
screenshot, input, and the phone's own screen test
(internal/screen/screen_android_test.go: where touches land, the phone
turned). `LONGARM_TEST_ROTATE_ACTIVITY` names an activity that turns
where Settings does not (MIUI's). An x86_64 emulator works too, with
`ANDROID_NDK_HOME` set (Go links android/amd64 with the NDK's clang).
CI cross-compiles android/arm64 but has no phone.

The app's flow (pair, join and start, stop, restart, start at boot,
remove) was run by hand on an API 35 emulator and has no scripted test
yet (todo/android.md). An emulator APK needs `liblongarmd.so` for x86_64
in `jniLibs/x86_64` (CGO_ENABLED=1, the NDK's clang); mobile.yml builds
arm64 only.
