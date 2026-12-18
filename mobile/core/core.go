// Package core is what gomobile binds for the Longarm phone app
// (docs/mobile.md): Start runs the phone core (internal/mobile) and gives
// the URL the app's WebView opens.
//
//	go run ./build web                                                    (in the repository root: the web UI it serves)
//	gomobile bind -target=android -androidapi 24 -o longarm.aar ./core   (in mobile/)
//	gomobile bind -target=ios -o Longarm.xcframework ./core
//
// Without `go run ./build web` the core serves only the placeholder page.
package core

import (
	"errors"
	"sync"

	"longarm/internal/mobile"
	"longarm/internal/version"
)

var (
	mu   sync.Mutex
	core *mobile.Core
)

// Start runs the core with its config under filesDir (the app's private
// files dir) and returns the page's URL; started already: the same URL.
func Start(filesDir string) (string, error) {
	mu.Lock()
	defer mu.Unlock()
	if core == nil {
		c, err := mobile.Start(mobile.ConfigDir(filesDir))
		if err != nil {
			return "", err
		}
		core = c
	}
	return core.URL(), nil
}

// Stop ends the core (the app is going away).
func Stop() {
	mu.Lock()
	defer mu.Unlock()
	if core != nil {
		core.Stop()
		core = nil
	}
}

// Version is the core's Longarm version.
func Version() string { return version.Version }

// This phone as a worker (Android; internal/mobile/phone.go): the native
// side (PhoneWorker.java) says where longarmd is, asks for the scripts it
// runs as the shell user and reports how they went.

var errNotStarted = errors.New("the core has not started")

func running() *mobile.Core {
	mu.Lock()
	defer mu.Unlock()
	return core
}

// SetPhone: the app's native library dir (liblongarmd.so), package, the
// phone's model and API level.
func SetPhone(libDir, pkg, model string, sdk int) error {
	c := running()
	if c == nil {
		return errNotStarted
	}
	c.SetPhone(mobile.PhoneEnv{LibDir: libDir, Package: pkg, Model: model, SDK: sdk})
	return nil
}

// PhoneScript is the shell script of op: start, stop, leave.
func PhoneScript(op string) (string, error) {
	c := running()
	if c == nil {
		return "", errNotStarted
	}
	return c.PhoneScript(op)
}

// PhoneEvent reports an operation's progress (done: finished, with errText
// on a failure).
func PhoneEvent(op, phase, errText, output string, done bool) {
	if c := running(); c != nil {
		c.PhoneEvent(op, phase, errText, output, done)
	}
}

// PhoneConf is the phone's worker settings as JSON ("{}" before the core
// starts).
func PhoneConf() string {
	if c := running(); c != nil {
		return c.PhoneConf()
	}
	return "{}"
}

// SetPhonePaired records whether the app is paired with wireless debugging.
func SetPhonePaired(paired bool) {
	if c := running(); c != nil {
		c.SetPhonePaired(paired)
	}
}
