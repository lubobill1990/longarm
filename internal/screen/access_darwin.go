//go:build darwin

package screen

import (
	"sync"

	"github.com/ebitengine/purego"
)

// The permission prompts (RequestAccess): optional symbols, looked up once.
var (
	accessOnce                    sync.Once
	cgRequestScreenCapture        func() bool        // macOS 10.15+
	axIsProcessTrustedWithOptions func(uintptr) bool // options: kAXTrustedCheckOptionPrompt
	kAXTrustedCheckOptionPrompt   uintptr
)

func loadAccess() {
	if cg := framework("CoreGraphics"); cg.err == nil {
		if p, err := purego.Dlsym(cg.h, "CGRequestScreenCaptureAccess"); err == nil {
			purego.RegisterFunc(&cgRequestScreenCapture, p)
		}
	}
	as := framework("ApplicationServices")
	if p := as.addr("AXIsProcessTrustedWithOptions"); p != 0 {
		purego.RegisterFunc(&axIsProcessTrustedWithOptions, p)
	}
	kAXTrustedCheckOptionPrompt = as.obj("kAXTrustedCheckOptionPrompt")
}

// RequestAccess asks macOS for what the remote desktop needs: Screen
// Recording (capture) and Accessibility (input). Missing ones are
// requested - the system's prompt, and longarmd listed in System Settings
// > Privacy & Security for its user to switch on; a grant takes effect
// for the next process (launchd restarts the agent). It reports what is
// allowed now.
func RequestAccess() (screenOK, inputOK bool) {
	if macLoad() != nil {
		return false, false
	}
	accessOnce.Do(loadAccess)
	screenOK = cgPreflightScreenCapture != nil && cgPreflightScreenCapture()
	if !screenOK && cgRequestScreenCapture != nil {
		screenOK = cgRequestScreenCapture()
	}
	inputOK = axIsProcessTrusted()
	if !inputOK && axIsProcessTrustedWithOptions != nil && kAXTrustedCheckOptionPrompt != 0 {
		opts := cfDict(kAXTrustedCheckOptionPrompt, kCFBooleanTrue)
		inputOK = axIsProcessTrustedWithOptions(opts)
		cfRelease(opts)
	}
	return screenOK, inputOK
}

// AccessGranted reports what this process is allowed, without asking.
// macOS decides Screen Recording once per process: a grant made later
// shows only in a new one (the agent checks with a child process).
func AccessGranted() (screenOK, inputOK bool) {
	if macLoad() != nil {
		return false, false
	}
	return cgPreflightScreenCapture != nil && cgPreflightScreenCapture(), axIsProcessTrusted()
}
