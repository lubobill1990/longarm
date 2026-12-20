# The phone app (docs/mobile.md)

## The desktop: clipboard, sound, sessions, UU's other features

The phone viewer has no clipboard sync (copy from the computer), no sound
or microphone, no Windows session switch (the display switch, a virtual
display, privacy mode and lock on leave are in the bar's pages). UU
Remote's that it lacks: a virtual mouse (a floating button with left /
right halves and a scroll strip - the precise right-click in Touch
mode), view only (DesktopStart.view_only: a reconnect), Lock / Restart /
Shut down as system operations (a worker call, not keys - Win+L is
refused as injected input), tablet touch mode (InjectTouchInput on the
worker). Sideways with the keyboard up the picture is small: it could
fill the width and follow the pointer above the keyboard. On Android,
opening the app from its icon while the viewer is open closes the viewer
(MainActivity is singleTask). Start from internal/mobile/desktop.go (the
stream's other messages are dropped there), DeskBar.tsx's settings sheet
and the two viewers (DesktopActivity.java, DesktopViewController.swift).

## The desktop bar over the keyboard before Android 11

A full-screen window isn't resized for the keyboard (adjustResize); from
Android 11 the viewer moves the bar up by the IME's inset, before it the
keyboard may cover the bar (DesktopActivity's insets listener). Not tried
on an Android 10 device.
## Lock and notifications

Face ID / fingerprint before the app opens (the device certificate is a
key to the user's machines), the key in the Keychain / Keystore instead of
the app's files, and notifications (a session ended, an agent waits for
input) through the hub (APNs / FCM). docs/mobile.md phase 3.

## Google Play: x86_64 and the upload's npm code

The Play bundle (mobile.yml play, docs/mobile.md "Google Play") has
longarmd for arm64 only: on an x86_64 device (a Chromebook, an emulator)
This phone has no worker to run. And like testflight, the play job runs
`npm ci` / `npx cap sync` with the upload key and Play's service account
in its environment (see the next item).

## TestFlight's npm code next to the App Store keys

mobile.yml's testflight job gets the web UI from a job without secrets
(#245), but still runs `npm ci` and `npx cap sync` in mobile/app itself,
with the App Store Connect key and the signing material in the job's
environment: a compromised npm package there could read them. Do the
Capacitor sync (and anything else that runs npm code) in a job without
secrets and hand the synced ios/ project to the signing job as an
artifact, as release.yml does with the web UI; the signing job then runs
only xcodebuild / fastlane.
