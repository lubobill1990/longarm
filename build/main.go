// Command build builds Longarm - the web UI and the binaries - the same way
// on Windows, macOS, Linux and in CI:
//
//	go run ./build                          everything for this machine, into ./bin
//	go run ./build web                      only the web UI (web/ -> internal/webui/dist)
//	go run ./build longarm longarmd         these binaries (the web UI too if one embeds it)
//	go run ./build -os linux -arch arm64    cross-compiled, into ./bin/linux-arm64
//	go run ./build -skip-web longarm-hub    with whatever internal/webui/dist holds
//	go run ./build -check-web               only check internal/webui/dist holds a built web UI
//
// The web UI needs Node.js: pnpm comes through npx, at the version of
// web/package.json's packageManager. The binaries need only Go; they are
// built with the flags of the releases (.goreleaser.yaml: CGO_ENABLED=0,
// -trimpath, -s -w, the tray with -tags production) and the same link-time
// settings from the environment (LONGARM_UPDATE_PUBKEY, LONGARM_DEFAULT_HUB,
// LONGARM_DEFAULT_HUB_CA, LONGARM_REPO_URL, LONGARM_MULTI_HUB). Releases (GoReleaser) build the
// binaries themselves; their before hook runs only `go run ./build
// -check-web`: the web UI is built beforehand (in CI by a job without
// secrets, release.yml "web"; locally `go run ./build web`).
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

// placeholder is the committed stand-in in internal/webui/dist (go:embed
// needs a file there); a web build keeps it.
const placeholder = "placeholder.html"

// rule: how a command differs from the default build.
type rule struct {
	only   string // the GOOS it is built for unless named ("" = every one)
	why    string // why it isn't built elsewhere
	tags   string
	gui    bool // -H windowsgui
	bare   bool // no version or other settings linked in
	noHub  bool // no built-in hub linked in
	native bool // needs cgo when not for Windows (named explicitly)
}

var rules = map[string]rule{
	// the macOS and Linux trays use the system WebView through cgo
	// (packaging/linux/goreleaser-tray.yaml): built only when named, natively
	"longarm-tray": {only: "windows", why: "the macOS / Linux tray needs cgo and the WebView dev packages: name it to build it natively",
		tags: "production", gui: true, native: true},
	// the MSI's pieces (packaging/windows/build-msi.ps1)
	"longarm-update":    {only: "windows", why: "the MSI's update service", noHub: true},
	"longarm-msihelper": {only: "windows", why: "the MSI's upgrade helper", gui: true, bare: true},
}

// linked: the link-time settings of the releases, from the environment
// (.goreleaser.yaml's ldflags).
var linked = []struct{ name, env string }{
	{"longarm/internal/update.PublicKey", "LONGARM_UPDATE_PUBKEY"},
	{"longarm/internal/version.DefaultHub", "LONGARM_DEFAULT_HUB"},
	{"longarm/internal/version.DefaultHubCA", "LONGARM_DEFAULT_HUB_CA"},
	{"longarm/internal/version.RepoURL", "LONGARM_REPO_URL"},
	{"longarm/internal/version.MultiHub", "LONGARM_MULTI_HUB"},
}

var verbose bool

func main() {
	goos := flag.String("os", runtime.GOOS, "target GOOS")
	goarch := flag.String("arch", runtime.GOARCH, "target GOARCH")
	out := flag.String("o", "", "output directory (default: bin/ in the repository; a cross build goes to <dir>/<os>-<arch>)")
	version := flag.String("version", "", `version linked in (default: none, the binaries say "dev")`)
	skipWeb := flag.Bool("skip-web", false, "don't build the web UI: embed what internal/webui/dist holds")
	checkWeb := flag.Bool("check-web", false, "build nothing: fail unless internal/webui/dist holds a built web UI (index.html and the files it references)")
	flag.BoolVar(&verbose, "v", false, "verbose: go build -v (the packages as they are compiled)")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: go run ./build [flags] [web | <command under cmd/>...]\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	start := time.Now()
	var err error
	switch {
	case *checkWeb && flag.NArg() > 0:
		err = errors.New("-check-web builds nothing: no targets")
	case *checkWeb:
		err = checkBuilt()
	default:
		err = build(*goos, *goarch, *out, *version, *skipWeb, flag.Args())
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "\nbuild FAILED: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("\nbuild: done in %s\n", since(start))
}

func build(goos, goarch, out, version string, skipWeb bool, targets []string) error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	if out == "" {
		out = "bin"
	} else if out, err = filepath.Abs(out); err != nil {
		return err
	}
	if err := os.Chdir(root); err != nil {
		return err
	}
	// only the web UI: no Go command to find
	if len(targets) > 0 && !slices.ContainsFunc(targets, func(t string) bool { return t != "web" }) {
		if skipWeb {
			return errors.New("-skip-web with only the web UI named: nothing to build")
		}
		return step("web UI", buildWeb)
	}
	cmds, err := commands(goos, goarch)
	if err != nil {
		return err
	}
	// what to build: the targets named, else everything this platform gets
	web := len(targets) == 0
	var bins []string
	for _, t := range targets {
		switch _, ok := cmds[t]; {
		case t == "web":
			web = true
		case ok:
			bins = append(bins, t)
		default:
			return fmt.Errorf("unknown target %q (web, %s)", t, strings.Join(slices.Sorted(maps.Keys(cmds)), ", "))
		}
	}
	if len(targets) == 0 {
		for name := range cmds {
			if r := rules[name]; r.only != "" && r.only != goos {
				fmt.Printf("build: skipping %s for %s (%s)\n", name, goos, r.why)
				continue
			}
			bins = append(bins, name)
		}
		slices.Sort(bins)
	}
	for _, b := range bins {
		web = web || cmds[b].ui
	}
	if web && skipWeb {
		web = false
		fmt.Println("build: -skip-web: the binaries embed what internal/webui/dist holds")
	}
	if web {
		if err := step("web UI", buildWeb); err != nil {
			return err
		}
	}
	if len(bins) == 0 {
		return nil
	}
	if goos == "windows" {
		// the exes' icon resources (cmd/<tool>/rsrc_windows_*.syso; packaging/icons/README.md)
		if err := step("icons", func() error { return run("", nil, "go", "run", "./packaging/icons") }); err != nil {
			return err
		}
	}
	dir := out
	if goos != runtime.GOOS || goarch != runtime.GOARCH {
		dir = filepath.Join(out, goos+"-"+goarch)
	}
	// one go build per set of flags (go builds their packages in parallel)
	type group struct {
		env, flags []string
		names      []string
	}
	var groups []*group
	for _, b := range bins {
		env, flags := goFlags(b, goos, goarch, version)
		i := slices.IndexFunc(groups, func(g *group) bool { return slices.Equal(g.env, env) && slices.Equal(g.flags, flags) })
		if i < 0 {
			groups = append(groups, &group{env: env, flags: flags})
			i = len(groups) - 1
		}
		groups[i].names = append(groups[i].names, b)
	}
	for _, g := range groups {
		args := append([]string{"build"}, g.flags...)
		args = append(args, "-o", dir+string(filepath.Separator))
		for _, b := range g.names {
			args = append(args, cmds[b].pkg)
		}
		if err := step(strings.Join(g.names, ", "), func() error { return run("", g.env, "go", args...) }); err != nil {
			return err
		}
	}
	fmt.Printf("\nbuild: %s in %s\n", strings.Join(bins, ", "), dir)
	return nil
}

// goFlags: the environment and go build flags of one command, as
// .goreleaser.yaml builds it.
func goFlags(name, goos, goarch, version string) (env, flags []string) {
	r := rules[name]
	env = []string{"GOOS=" + goos, "GOARCH=" + goarch, "CGO_ENABLED=0"}
	tags := r.tags
	if r.native && goos != "windows" {
		env[2] = "CGO_ENABLED=1"
		if goos == "linux" {
			tags = "traynative," + tags
		}
	}
	ld := []string{"-s -w"}
	if r.gui && goos == "windows" {
		ld = append(ld, "-H windowsgui")
	}
	if !r.bare {
		if version != "" {
			ld = append(ld, "-X longarm/internal/version.Version="+strings.TrimPrefix(version, "v"))
		}
		for _, l := range linked {
			if r.noHub && strings.Contains(l.name, "DefaultHub") {
				continue
			}
			if v := os.Getenv(l.env); v != "" {
				ld = append(ld, "-X "+l.name+"="+v)
			}
		}
	}
	flags = []string{"-trimpath", "-ldflags", strings.Join(ld, " ")}
	if tags != "" {
		flags = append(flags, "-tags", tags)
	}
	if verbose {
		flags = append(flags, "-v")
	}
	return env, flags
}

type command struct {
	pkg string
	ui  bool // embeds the web UI
}

// commands: the main packages under cmd/ and whether each embeds the web
// UI, for the target platform.
func commands(goos, goarch string) (map[string]command, error) {
	c := exec.Command("go", "list", "-f", `{{if eq .Name "main"}}{{.ImportPath}} {{join .Deps " "}}{{end}}`, "./cmd/...")
	c.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
	c.Stderr = os.Stderr
	b, err := c.Output()
	if err != nil {
		return nil, fmt.Errorf("go list ./cmd/...: %w", err)
	}
	cmds := map[string]command{}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		cmds[pathBase(f[0])] = command{pkg: "./cmd/" + pathBase(f[0]), ui: slices.Contains(f[1:], "longarm/internal/webui")}
	}
	return cmds, nil
}

// buildWeb: pnpm install + build in web/, the result copied into
// internal/webui/dist (embedded by longarm-hub, longarm-tray and the phone
// app's core).
func buildWeb() error {
	if _, err := exec.LookPath("npx"); err != nil {
		return errors.New("the web UI needs Node.js (npx) - https://nodejs.org; or -skip-web to embed what internal/webui/dist holds")
	}
	b, err := os.ReadFile(filepath.Join("web", "package.json"))
	if err != nil {
		return err
	}
	var pkg struct {
		PackageManager string `json:"packageManager"`
	}
	if err := json.Unmarshal(b, &pkg); err != nil || !strings.HasPrefix(pkg.PackageManager, "pnpm@") {
		return fmt.Errorf("web/package.json: no packageManager pnpm@<version> (%v)", err)
	}
	pnpm := []string{"-y", pkg.PackageManager}
	if err := run("web", nil, "npx", append(pnpm, "install", "--frozen-lockfile")...); err != nil {
		return err
	}
	if err := run("web", nil, "npx", append(pnpm, "run", "build")...); err != nil {
		return err
	}
	// internal/webui/dist: everything but the committed placeholder replaced
	if err := os.MkdirAll(dist, 0o755); err != nil {
		return err
	}
	old, err := os.ReadDir(dist)
	if err != nil {
		return err
	}
	for _, e := range old {
		if e.Name() != placeholder {
			if err := os.RemoveAll(filepath.Join(dist, e.Name())); err != nil {
				return err
			}
		}
	}
	src := filepath.Join("web", "dist")
	n := 0
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dist, rel), 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		n++
		return os.WriteFile(filepath.Join(dist, rel), b, 0o644)
	})
	if err != nil {
		return err
	}
	fmt.Printf("build: %d files copied to %s\n", n, dist)
	return checkWeb(dist)
}

// dist: where the built web UI goes (internal/webui embeds it).
var dist = filepath.Join("internal", "webui", "dist")

// checkBuilt: -check-web, the repository's internal/webui/dist.
func checkBuilt() error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	if err := checkWeb(filepath.Join(root, dist)); err != nil {
		return fmt.Errorf("%w - build it first: go run ./build web", err)
	}
	fmt.Printf("build: %s holds a built web UI\n", dist)
	return nil
}

// localRef: a src or href in index.html.
var localRef = regexp.MustCompile(`\b(?:src|href)\s*=\s*["']([^"']*)["']`)

// checkWeb: dir holds a built web UI - a non-empty index.html that loads
// files under assets/, and every local file it references there - not
// only the placeholder, which the binaries would serve in its place.
func checkWeb(dir string) error {
	b, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: no index.html (no web UI built there)", dir)
	} else if err != nil {
		return err
	}
	if strings.TrimSpace(string(b)) == "" {
		return fmt.Errorf("%s: index.html is empty", dir)
	}
	assets := 0
	for _, m := range localRef.FindAllStringSubmatch(string(b), -1) {
		ref := m[1]
		if i := strings.IndexAny(ref, "?#"); i >= 0 {
			ref = ref[:i]
		}
		// local: /x or ./x (not //host, http:, data: ...)
		if !strings.HasPrefix(ref, "./") && (!strings.HasPrefix(ref, "/") || strings.HasPrefix(ref, "//")) {
			continue
		}
		rel := strings.TrimPrefix(path.Clean("/"+ref), "/")
		if rel == "" {
			continue
		}
		if strings.HasPrefix(rel, "assets/") {
			assets++
		}
		if fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil || fi.IsDir() {
			return fmt.Errorf("%s: index.html references %s, which is missing", dir, m[1])
		}
	}
	if assets == 0 {
		return fmt.Errorf("%s: index.html loads nothing from assets/ (not a web UI build)", dir)
	}
	return nil
}

// step runs one named step and says how long it took; its error names it.
func step(name string, f func() error) error {
	fmt.Printf("\n==> %s\n", name)
	start := time.Now()
	if err := f(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	fmt.Printf("==> %s: ok (%s)\n", name, since(start))
	return nil
}

// run runs a command in dir ("" = the repository root) with env added,
// its output going to ours; it prints the command first.
func run(dir string, env []string, name string, args ...string) error {
	line := name
	for _, a := range args {
		if strings.ContainsAny(a, " \t") {
			a = `"` + a + `"`
		}
		line += " " + a
	}
	if dir != "" {
		line = "(cd " + dir + " && " + line + ")"
	}
	if len(env) > 0 {
		line = strings.Join(env, " ") + " " + line
	}
	fmt.Println("$ " + line)
	c := exec.Command(name, args...)
	c.Dir = dir
	c.Env = append(os.Environ(), env...)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		return fmt.Errorf("%s: %w", line, err)
	}
	return nil
}

// repoRoot: the directory of the longarm module's go.mod, from here up.
func repoRoot() (string, error) {
	d, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if b, err := os.ReadFile(filepath.Join(d, "go.mod")); err == nil && strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0]) == "module longarm" {
			return d, nil
		}
		up := filepath.Dir(d)
		if up == d {
			return "", errors.New("not inside the Longarm repository (no go.mod of module longarm)")
		}
		d = up
	}
}

func pathBase(p string) string { return p[strings.LastIndex(p, "/")+1:] }

func since(t time.Time) string { return time.Since(t).Round(100 * time.Millisecond).String() }
