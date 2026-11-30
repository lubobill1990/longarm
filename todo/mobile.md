# The phone app (docs/mobile.md)

## The desktop: clipboard, sound, sessions, virtual displays

The phone viewer has no clipboard sync, no sound or microphone, no
Windows session switch and no virtual display (the display switch,
privacy mode and lock on leave are in the bar's settings). On Android,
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

## Android releases

TestFlight ships the iOS app from main; Android has no signed release
build or store listing yet: the APK is a debug build (mobile.yml's
android job).
