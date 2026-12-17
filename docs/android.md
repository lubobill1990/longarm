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
where Settings does not (MIUI's). CI cross-compiles android/arm64 but
has no phone.
