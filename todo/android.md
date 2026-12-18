# todo: Android workers (docs/android.md)

## No release builds, no self-update

Releases build no android/arm64 longarmd (`.goreleaser.yaml`), so a
phone's longarmd is a hand-built one and `longarmd update` has nothing to
fetch ("this build has no update public key" for dev builds anyway). Add
the target to the release, the hub's downloads and `internal/update`'s
asset names; self-update swaps the binary in place, which works for a
file under `/data/local/tmp`.

## The local control API does not listen

`longarmd status`, `jobs`, `logs`, `kill` on the phone itself fail:
binding the unix socket in `/data/local/tmp/longarm-2000/` is denied
(SELinux: the shell domain may not create socket files in
shell_data_file). Remote commands are unaffected. An abstract-namespace
socket (`@longarmd-...`), which Android allows the shell user, with the
peer's uid checked (SO_PEERCRED), would do; start from internal/localapi.

## The remote desktop types ASCII only

`input text` maps characters through the virtual keyboard's key map: no
Chinese, no accents (`Text` refuses them). Android has no shell way to
commit text to the focused field; a small IME of our own (in the phone
app, set with `ime set` for the session and back after) could take text
over a socket. Also missing: the clipboard, sound, a second display
(`--display-id`), and the virtual mouse's precise right-click (the right
button is Back).

## The app's flow has no scripted test

Pairing, join and start, stop, restart, start at boot and remove were run
by hand on an emulator (docs/android.md "Tests"). A script could drive
them as that run did - uiautomator for Settings and the notification's
reply, taps on the page, `run-as` to read phone.json - against an x86_64
emulator image in CI (KVM runners).

## A recording restarts every 3 minutes

`screenrecord` stops after 180 s (Android 13's maximum); the source
starts the next at once, a
new key frame, a picture or two late. The way out is our own encoder
loop (MediaCodec + a virtual display through `app_process`, as scrcpy
does), which also gives the key frames on request that now cost a new
recording (~250 ms).
