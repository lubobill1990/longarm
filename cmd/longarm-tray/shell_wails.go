//go:build windows || (darwin && cgo) || (linux && cgo && traynative)

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"longarm/internal/tray"
	"longarm/internal/webui"
)

// The Wails v3 shell: a system tray icon and a frameless, always-on-top
// popup window next to it (a floating panel): left click toggles it, it is
// draggable by its title bar, and it stays where it was dragged to. It
// stays open until closed (pinned, the default); with auto-hide (the pin
// button off, remembered in tray-window.json) it hides when it loses the
// focus - but never while a sign-in or a role change runs (the browser
// takes the focus to show the /link page; the code must stay visible). The
// window shows the loopback server's /tray page (the server streams SSE,
// which Wails' asset server cannot on Windows).
//
// It behaves as an app, not a browser: no default context menu (the page
// has its own Copy / Paste menu for text), no browser accelerator keys
// (reload, print, find, zoom, devtools - Wails turns them off; editing keys
// stay), no zoom, no status bar, no file drops; devtools only in
// development builds (release builds use the "production" tag); links
// open in the system browser (the page sends them to /trayapi/open).
//
// A popup that shows nothing heals itself (heal): the page makes requests
// all the time (its pool stream), so a webview that makes none for a while
// lost it - WebView2 restarted its processes and came back blank, or on
// the URL whose one-time code is spent and without the session cookie
// (which lived in the old process). It gets the page again with a fresh
// code, then, if that doesn't bring it back, a new window.
//
// A new screen gets a new popup (screenChanged): a Remote Desktop session
// that connects again from another client (another resolution or scale)
// leaves the hidden popup sized for the old screen - and often its webview
// blank (its processes restarted with the display). A new window, created
// at the new scale with a fresh code, is the fix for both; it comes up by
// the tray again (a dragged-to place may be off the new screen). On
// Windows the popup is placed from the taskbar monitor's current DPI and
// work area (placePopup), not from Wails' cached screens.

// The popup's default size, in DIPs.
const (
	popupWidth  = 460
	popupHeight = 780
)

// screenSettle: how long a new screen has to stay before the popup is
// replaced (a reconnect changes resolution, scale and work area in turn).
const screenSettle = 2 * time.Second

type desktop struct {
	app  *application.App
	tray *application.SystemTray
	srv  *tray.Server
	log  *slog.Logger

	mu        sync.Mutex
	win       *application.WebviewWindow // the popup (replaced by heal)
	prefsDir  string
	busy      func() bool // a sign-in or a role change runs: never hide
	pinned    bool
	placed    bool      // dragged by the user: keep the position
	movedByUs time.Time // programmatic positioning (not a user drag)
	hiddenAt  time.Time
	loadedAt  time.Time // the popup was (re)created or sent to the page
	heals     int       // heal steps taken since the page was last alive
	screenT   *time.Timer
	unloaded  bool        // hidden long enough: the page is unloaded (see unload)
	replacing sync.Mutex  // one replace at a time (see replace)
	unloadT   *time.Timer // the unload after a Hide
}

// tellShown tells a window's page whether it is seen (a "longarm:shown"
// event: appShell's pageHidden) - its timed refreshes pause while not.
// WebView2 never hears it from Wails, which keeps a hidden window
// "visible" (document.hidden stays false).
func tellShown(w *application.WebviewWindow, shown bool) {
	w.ExecJS(fmt.Sprintf("window.dispatchEvent(new CustomEvent('longarm:shown', {detail: %t}))", shown))
}

// unloadAfter: how long the popup stays hidden with its page before the
// page is unloaded (a reopen within it is instant).
const unloadAfter = 30 * time.Second

// pageGrace: how long a popup may be without a request of its page before
// it counts as blank (the page's stream reconnects within seconds).
const pageGrace = 60 * time.Second

func (d *desktop) popup() *application.WebviewWindow {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.win
}

// newPopup creates the popup window at url (hidden) with its handlers.
func (d *desktop) newPopup(url string) *application.WebviewWindow {
	w := d.app.Window.NewWithOptions(popupOptions(url, tray.CurrentPopupBackground(d.prefsDir)))
	w.OnWindowEvent(events.Common.WindowLostFocus, func(*application.WindowEvent) {
		// a short delay: focus can bounce while the window is being shown
		time.AfterFunc(150*time.Millisecond, func() {
			if d.popup() == w && d.autoHide() && w.IsVisible() && !w.IsFocused() {
				d.Hide()
			}
		})
	})
	w.OnWindowEvent(events.Common.WindowDidMove, func(*application.WindowEvent) {
		d.mu.Lock()
		if time.Since(d.movedByUs) > 500*time.Millisecond && w.IsVisible() {
			d.placed = true
		}
		d.mu.Unlock()
	})
	d.mu.Lock()
	d.win, d.loadedAt = w, time.Now()
	d.mu.Unlock()
	return w
}

// heal gets a blank popup its page back (see desktop): the page again with
// a fresh code, then a new window - one step per pageGrace, so a page that
// is just slow to load gets the time to.
func (d *desktop) heal(why string) {
	d.mu.Lock()
	unloaded := d.unloaded
	d.mu.Unlock()
	if unloaded {
		return // blank on purpose (unload): show loads it
	}
	if d.srv.PageLive(pageGrace) {
		d.mu.Lock()
		d.heals = 0
		d.mu.Unlock()
		return
	}
	d.mu.Lock()
	if time.Since(d.loadedAt) < pageGrace {
		d.mu.Unlock()
		return
	}
	step := d.heals
	d.heals++
	old := d.win
	d.loadedAt = time.Now()
	d.mu.Unlock()
	url := d.srv.URL("/tray")
	if step%2 == 0 {
		d.log.Warn("tray popup: the page is not loaded; loading it again", "why", why, "attempt", step+1)
		old.SetURL(url)
		return
	}
	d.log.Warn("tray popup: still no page; replacing the window", "why", why, "attempt", step+1)
	d.replace(old, url)
}

// replace puts a new popup at url in old's place (shown if old was). The
// owner had two or three popups up whose close buttons did nothing (they
// hide the current popup): two replaces at once, not Close (which, tried
// on its own, always destroyed the window). The old one is still hidden
// before it is closed, and windowLeft logs one that outlives Close
// (Windows) - neither should happen now.
func (d *desktop) replace(old *application.WebviewWindow, url string) {
	// One at a time, and only the popup still in use: a new screen and heal
	// both replace it, and two at once each made a new popup from the same
	// old one - the tray kept the last, the other stayed up for good (the
	// owner's popups that would not close: Wails' Close itself works).
	d.replacing.Lock()
	defer d.replacing.Unlock()
	if d.popup() != old {
		return // replaced meanwhile
	}
	visible := old.IsVisible()
	d.mu.Lock()
	if d.unloaded && !visible {
		url = "about:blank" // unloaded: it stays so (show loads it)
	}
	d.mu.Unlock()
	d.newPopup(url) // before closing the old one: the app never runs out of windows
	native := old.NativeWindow()
	old.Hide()
	old.Close()
	if native != nil {
		time.AfterFunc(2*time.Second, func() {
			if windowLeft(native) {
				d.log.Warn("tray popup: a replaced window outlived Close (hidden)")
			}
		})
	}
	if visible {
		d.show()
	}
}

// screenChanged: the display changed or the session connected again (see
// desktop); once the screen settles, a new popup by the tray.
func (d *desktop) screenChanged() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.screenT != nil {
		d.screenT.Stop()
	}
	d.screenT = time.AfterFunc(screenSettle, func() {
		d.mu.Lock()
		old := d.win
		d.placed, d.heals = false, 0
		d.mu.Unlock()
		d.log.Info("tray popup: new screen; replacing the window")
		d.replace(old, d.srv.URL("/tray"))
	})
}

func (d *desktop) Pinned() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.pinned
}

func (d *desktop) SetPinned(p bool) {
	d.mu.Lock()
	d.pinned = p
	dir := d.prefsDir
	d.mu.Unlock()
	if dir != "" {
		tray.SaveWindowPrefs(dir, tray.WindowPrefs{AutoHide: !p})
	}
}

// autoHide: the popup hides on losing the focus (the user's choice, and no
// sign-in in progress).
func (d *desktop) autoHide() bool {
	return !d.Pinned() && (d.busy == nil || !d.busy())
}

func (d *desktop) Hide() {
	d.mu.Lock()
	d.hiddenAt = time.Now()
	w := d.win
	d.mu.Unlock()
	w.Hide()
	tellShown(w, false)
	d.mu.Lock()
	if d.unloadT != nil {
		d.unloadT.Stop()
	}
	d.unloadT = time.AfterFunc(unloadAfter, d.unload)
	d.mu.Unlock()
}

// unload: the popup hidden a while, its page goes (about:blank) - its
// stream of the workers (the daemon's pool view, the hub's fleet) and its
// polls with it. A hidden page kept them all up: WebView2 is never told
// the window is hidden (Wails keeps it "visible"), so document.hidden
// stayed false. Not while shown again or while a sign-in runs.
func (d *desktop) unload() {
	d.mu.Lock()
	w := d.win
	skip := d.unloaded || (d.busy != nil && d.busy())
	d.mu.Unlock()
	if skip || w.IsVisible() {
		return
	}
	d.mu.Lock()
	d.unloaded = true
	d.mu.Unlock()
	w.SetURL("about:blank")
}

// load puts the popup's page in (the tray's page, or url) and counts it as
// loaded now: after an unload or for `longarm ui open`.
func (d *desktop) load(url string) {
	d.mu.Lock()
	d.unloaded, d.loadedAt, d.heals = false, time.Now(), 0
	if d.unloadT != nil {
		d.unloadT.Stop()
	}
	w := d.win
	d.mu.Unlock()
	w.SetURL(url)
}

func (d *desktop) show() {
	d.mu.Lock()
	unloaded := d.unloaded
	if d.unloadT != nil {
		d.unloadT.Stop()
	}
	d.mu.Unlock()
	if unloaded {
		d.load(d.srv.URL("/tray")) // a fresh code: the page loads anew
	} else {
		d.heal("shown") // blank since: the page first
	}
	d.mu.Lock()
	placed := d.placed
	if !placed {
		d.movedByUs = time.Now()
	}
	w := d.win
	d.mu.Unlock()
	if !placed && !placePopup(w) {
		d.tray.PositionWindow(w, 8)
	}
	d.applyTheme() // the system's app mode may have changed meanwhile
	w.Show().Focus()
	tellShown(w, true)
}

// applyTheme sets the window's background (what shows before and around
// the page) to the effective theme's: no dark flash for light themes.
func (d *desktop) applyTheme() {
	d.popup().SetBackgroundColour(rgba(tray.CurrentPopupBackground(d.prefsDir)))
}

// ThemeChanged: Settings > Appearance changed (tray.ThemeListener).
func (d *desktop) ThemeChanged() { d.applyTheme() }

func rgba(c tray.RGB) application.RGBA { return application.NewRGB(c.R, c.G, c.B) }

// toggle is the tray icon's left click. Clicking the icon while the popup
// is open first takes the focus away (which hides it): treat a click right
// after that as "close".
func (d *desktop) toggle() {
	d.mu.Lock()
	recent := time.Since(d.hiddenAt) < 400*time.Millisecond
	d.mu.Unlock()
	if d.popup().IsVisible() || recent {
		d.Hide()
		return
	}
	d.show()
}

// inAppBundle: this executable is an app bundle's (macOS: Contents/MacOS/
// of a .app with an Info.plist; symlinks resolved).
func inAppBundle() bool {
	self, err := os.Executable()
	if err != nil {
		return false
	}
	if r, err := filepath.EvalSymlinks(self); err == nil {
		self = r
	}
	macos := filepath.Dir(self)
	contents := filepath.Dir(macos)
	if filepath.Base(macos) != "MacOS" || filepath.Base(contents) != "Contents" || !strings.HasSuffix(filepath.Dir(contents), ".app") {
		return false
	}
	_, err = os.Stat(filepath.Join(contents, "Info.plist"))
	return err == nil
}

// wailsShell implements tray.Shell.
type wailsShell struct {
	tray  *application.SystemTray
	notes *notifications.NotificationService // nil: no notifications (macOS outside Longarm.app)
	seq   int
	mu    sync.Mutex
	authz int // macOS: 0 not asked, 1 asking, 2 asked (s.mu)
}

func (s *wailsShell) SetIcon(png []byte)     { s.tray.SetIcon(png) }
func (s *wailsShell) SetTooltip(text string) { s.tray.SetTooltip(text) }
func (s *wailsShell) Notify(title, body string) {
	if s.notes == nil {
		fmt.Println("notification:", title, body)
		return
	}
	if runtime.GOOS == "darwin" {
		// macOS shows an app's notifications once the user allowed them:
		// asked with the first one (the system's prompt, then remembered).
		// In the background - the prompt waits for the user (Wails: up to
		// 3 minutes) - and again with a later one if asking failed.
		s.mu.Lock()
		ask := s.authz == 0
		if ask {
			s.authz = 1
		}
		s.mu.Unlock()
		if ask {
			go func() {
				ok, err := s.notes.RequestNotificationAuthorization()
				s.mu.Lock()
				if err != nil {
					s.authz = 0
				} else {
					s.authz = 2
				}
				s.mu.Unlock()
				if err != nil || !ok {
					fmt.Println("notifications not allowed:", ok, err)
				}
			}()
		}
	}
	s.mu.Lock()
	s.seq++
	id := fmt.Sprintf("longarm-tray-%d", s.seq)
	s.mu.Unlock()
	if err := s.notes.SendNotification(notifications.NotificationOptions{ID: id, Title: title, Body: body}); err != nil {
		fmt.Println("notification:", title, body, err)
	}
}

// popupOptions: the popup window (and its WebView2 settings: an app, not a
// browser) with its background (the effective theme's) set before the page
// loads.
func popupOptions(url string, bg tray.RGB) application.WebviewWindowOptions {
	return application.WebviewWindowOptions{
		Name: "popup", Title: "Longarm", Width: popupWidth, Height: popupHeight, MinWidth: 360, MinHeight: 300,
		Frameless: true, AlwaysOnTop: true, Hidden: true, URL: url,
		BackgroundColour: rgba(bg),
		Windows:          application.WindowsWindow{HiddenOnTaskbar: true},
		// the page's own menu (Copy / Paste) only; no zoom, no file drops;
		// devtools follow the build (on without the production tag)
		DefaultContextMenuDisabled: true,
		ZoomControlEnabled:         false,
		EnableFileDrop:             false,
		DevToolsEnabled:            !releaseBuild,
	}
}

// sessionsOptions: the Sessions window (docs/agent-sessions-ui.md section
// 5) - a resizable app window (no zoom, no file drops, no default context
// menu, like the popup). On Windows it is frameless: the page draws the
// title bar (WebView2's), as Windows Terminal does - it drags the window
// ("wails:drag"), resizes it from its edges ("wails:resize:<edge>": the
// webview covers the whole window, so they are the page's) and has the
// buttons (/trayapi/sessions/window). Wails keeps a frameless window's
// shadow and Windows 11's rounded corners (DWM frame decorations).
func sessionsOptions(url string, bg tray.RGB) application.WebviewWindowOptions {
	return application.WebviewWindowOptions{
		Name: "sessions", Title: "Longarm Sessions", Width: 1200, Height: 760, MinWidth: 640, MinHeight: 400,
		// frameless only with the built page: the placeholder (a build
		// without the web UI) has no bar to move, size or close it
		URL: url, BackgroundColour: rgba(bg), Frameless: runtime.GOOS == "windows" && webui.Built(),
		DefaultContextMenuDisabled: true,
		ZoomControlEnabled:         false,
		EnableFileDrop:             false,
		DevToolsEnabled:            !releaseBuild,
	}
}

// sessionsWindow is the Sessions window: created when first opened;
// closing it hides it (re-opening is instant), quitting the tray closes it.
type sessionsWindow struct {
	app      *application.App
	srv      *tray.Server
	prefsDir string

	mu  sync.Mutex
	win *application.WebviewWindow
}

// open shows the window at the location hash ("": as it is) and focuses
// it; an open window only gets the new hash (the page follows hashchange).
func (s *sessionsWindow) open(hash string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.win == nil:
		s.win = s.app.Window.NewWithOptions(sessionsOptions(s.srv.SessionsURL(hash, true), tray.CurrentPopupBackground(s.prefsDir)))
		s.win.RegisterHook(events.Common.WindowClosing, s.hideOnClose)
	case hash != "":
		js, _ := json.Marshal(hash) // a JS string literal
		s.win.ExecJS("location.hash = " + string(js))
	}
	if s.win.IsMinimised() {
		s.win.Restore()
	}
	s.win.Show().Focus()
	tellShown(s.win, true)
}

// control is the page's title bar (tray.Server.SessionsWindow): minimise,
// toggle-maximise, close (hides it, as the native close did) or "" (only
// the state); whether it is maximised; false: not opened yet.
func (s *sessionsWindow) control(action string) (maximised, ok bool) {
	s.mu.Lock()
	w := s.win
	s.mu.Unlock()
	if w == nil {
		return false, false
	}
	switch action {
	case "minimise":
		w.Minimise()
	case "toggle-maximise":
		w.ToggleMaximise()
	case "close":
		w.Hide()
		tellShown(w, false)
	}
	return w.IsMaximised(), true
}

// hideOnClose: the close button hides the window, unless the tray quits.
func (s *sessionsWindow) hideOnClose(e *application.WindowEvent) {
	if s.app.Context().Err() != nil {
		return
	}
	e.Cancel()
	s.win.Hide()
	tellShown(s.win, false) // its terminal lists rest; the tabs stay connected
}

// pauseLabel is the menu item that pauses (or, paused, resumes) this
// machine's worker.
func pauseLabel(paused bool) string {
	if paused {
		return "Resume this machine"
	}
	return "Pause this machine (no new jobs)"
}

func runGUI(ctx context.Context, o tray.Options, startDaemon func() error) error {
	prefs := tray.LoadWindowPrefs(o.LongarmConfigDir)
	d := &desktop{prefsDir: o.LongarmConfigDir, pinned: !prefs.AutoHide, log: o.Log}
	srv, err := tray.NewServer(o, d, "")
	if err != nil {
		return err
	}
	d.srv, d.busy = srv, srv.Busy
	go srv.Serve()
	defer srv.Close()

	// macOS notifications need the app's bundle identifier: outside
	// Longarm.app (a bare build) Wails' service would fail the whole start.
	var notes *notifications.NotificationService
	var services []application.Service
	if runtime.GOOS != "darwin" || inAppBundle() {
		notes = notifications.New()
		services = append(services, application.NewService(notes))
	}
	app := application.New(application.Options{
		Name:        "longarm-tray",
		Description: "Longarm tray: worker pool, latency, jobs",
		Logger:      o.Log, // Wails' own (WebView2 failures and recovery) into tray.log
		Assets:      application.AssetOptions{Handler: http.NotFoundHandler()},
		Services:    services,
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID:               "com.longarm.tray",
			OnSecondInstanceLaunch: func(application.SecondInstanceData) { d.show() },
		},
		Mac: application.MacOptions{ActivationPolicy: application.ActivationPolicyAccessory},
	})
	d.app = app
	sessions := &sessionsWindow{app: app, srv: srv, prefsDir: o.LongarmConfigDir}
	srv.OpenSessions = sessions.open
	srv.SessionsWindow = sessions.control
	// `longarm ui open`: the popup at a page (a fresh code: the page loads
	// anew at its tab)
	srv.ShowPopup = func(path string) {
		d.load(srv.URL(path))
		d.show()
	}
	d.newPopup(srv.URL("/tray"))
	onDisplayChange(d.screenChanged)
	defer onDisplayChange(nil)

	t := app.SystemTray.New()
	d.tray = t
	t.SetIcon(tray.IconPNG(nil))
	t.SetTooltip("Longarm")
	t.OnClick(d.toggle)
	menu := app.NewMenu()
	menu.Add("Show panel").OnClick(func(*application.Context) { d.show() })
	signIn := menu.Add("Sign in…")
	signIn.OnClick(func(*application.Context) {
		srv.AutoSignIn() // when one is needed: the code at once
		d.show()
	})
	signIn.SetHidden(!srv.SignInNeeded()) // signed in: nothing to offer (another account: the Account tab)
	menu.Add("Open hub panel").OnClick(func(*application.Context) {
		if u := tray.HubURL(o); u != "" {
			tray.OpenURL(u)
		}
	})
	menu.Add("Open in browser").OnClick(func(*application.Context) { tray.OpenURL(srv.URL("/tray")) })
	menu.Add("Reset position").OnClick(func(*application.Context) {
		d.mu.Lock()
		d.placed = false
		d.mu.Unlock()
		d.show()
	})
	menu.AddSeparator()
	// Closing the tray leaves this machine working (its worker, your
	// forwards): the menu says so, and offers pausing the worker or quitting
	// Longarm here (internal/tray/machine.go).
	pause := menu.Add(pauseLabel(false))
	pause.SetHidden(true) // until the local worker answers
	menu.AddSeparator()
	menu.Add("Close tray (keeps working)").OnClick(func(*application.Context) { app.Quit() })
	quitAll := menu.Add("Quit Longarm on this machine…")
	t.SetMenu(menu)

	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	shell := &wailsShell{tray: t, notes: notes}
	refresh := func() tray.MachineState {
		st := srv.MachineState(cctx)
		pause.SetHidden(!st.Worker)
		pause.SetLabel(pauseLabel(st.Draining))
		signIn.SetHidden(!srv.SignInNeeded())
		menu.Update()
		return st
	}
	go func() {
		for {
			refresh()
			select {
			case <-cctx.Done():
				return
			case <-time.After(10 * time.Second):
			}
		}
	}()
	go func() { // a blank popup heals before it is opened
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-cctx.Done():
				return
			case <-t.C:
				d.heal("no page requests")
			}
		}
	}()
	pause.OnClick(func(*application.Context) {
		go func() {
			st := srv.MachineState(cctx)
			if err := srv.PauseWorker(cctx, !st.Draining); err != nil {
				shell.Notify("Longarm", "Could not "+strings.ToLower(pauseLabel(st.Draining))+": "+err.Error())
			} else if st.Draining {
				shell.Notify("Longarm", "This machine takes new jobs again.")
			} else {
				shell.Notify("Longarm", "Paused: this machine takes no new jobs. Running jobs and sessions continue.")
			}
			refresh()
		}()
	})
	quitAll.OnClick(func(*application.Context) {
		st := srv.MachineState(cctx)
		dlg := app.Dialog.Question().SetTitle("Quit Longarm on this machine?").SetMessage(tray.QuitSummary(st))
		yes := dlg.AddButton("Quit Longarm")
		no := dlg.AddButton("Cancel")
		dlg.SetDefaultButton(no)
		dlg.SetCancelButton(no)
		yes.OnClick(func() {
			go func() {
				if problems := srv.QuitLongarm(st); len(problems) > 0 {
					shell.Notify("Longarm", "Quit, but: "+strings.Join(problems, "; "))
				}
				app.Quit()
			}()
		})
		dlg.Show()
	})
	ctrl := tray.NewController(o, shell, startDaemon)
	ctrl.Want = srv.WantDaemon
	ctrl.Dir, ctrl.Others = srv.HubDir, srv.OtherHubs
	go ctrl.Run(cctx)
	go ctrl.RunOthers(cctx)
	go srv.WatchSignIn(cctx, shell.Notify)
	go func() {
		if err := srv.ServeControl(cctx); err != nil {
			o.Log.Warn("longarm ui open: no control channel", "err", err)
		}
	}()
	// a sign-in's code: the popup up (it stays: Busy), the code on the
	// clipboard, and a notification with it (when the popup is hidden
	// behind something after all)
	srv.OnSignInCode = func(c tray.SignInCode) {
		d.show()
		copied := app.Clipboard.SetText(c.Code)
		body := "Enter it at " + c.URL + " (opened in your browser)."
		if copied {
			body = "Copied to the clipboard. " + body
		}
		shell.Notify("Longarm sign-in code: "+c.Code, body)
	}
	go func() {
		<-ctx.Done()
		app.Quit()
	}()
	// started by the installer (--signin), or the first start of this
	// version: a sign-in that is needed starts by itself (the code shows at
	// once); without a known hub the popup asks for one
	first := tray.FirstStart(o.LongarmConfigDir, o.Version)
	if (o.ShowSignIn || first) && srv.NeedsSignIn() {
		time.AfterFunc(1500*time.Millisecond, func() {
			srv.AutoSignIn()
			d.show()
		})
	}
	return app.Run()
}
