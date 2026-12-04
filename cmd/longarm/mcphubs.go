package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"longarm/internal/client"
)

// Several hubs in the MCP server (docs/multi-hub.md): `longarm mcp` works
// with its hub (--hub, the current one), and a tool call that names a
// worker "<worker>@<hub>" runs against that hub - its own session (config
// dir, certificate, hub connection), opened on first use and kept. The
// "@<hub>" is removed before the tool sees its arguments, and the workers
// it answers with are named "<worker>@<hub>" again, so a follow-up call
// (fleet_job_wait with that worker) goes to the same hub. One call, one
// hub.

// mcpHubs are the sessions of the other hubs tool calls named, by hub.
type mcpHubs struct {
	mu sync.Mutex
	s  map[string]*session
}

// hubFields: the input fields that name workers (cmdSpec's worker, jobRef's,
// speedtest's worker2, fleet_link's on and target "<worker>:<port>").
var hubFields = map[string]bool{"worker": true, "worker2": true, "on": true, "target": true}

// forHub is the tools for hub (opened on first use).
func (t *mcpTools) forHub(hub string) (*mcpTools, error) {
	t.hubs.mu.Lock()
	defer t.hubs.mu.Unlock()
	if s := t.hubs.s[hub]; s != nil {
		return &mcpTools{s: s, hubs: t.hubs}, nil
	}
	s, err := openSessionIn(client.HubDir(baseConfigDir, hub), false)
	if err != nil {
		return nil, fmt.Errorf("hub %s: %w", hub, err)
	}
	s.dialer.OneShot = false // long-lived, as the server's own
	go s.dialer.WatchTrust(context.Background(), nil)
	if t.hubs.s == nil {
		t.hubs.s = map[string]*session{}
	}
	t.hubs.s[hub] = s
	return &mcpTools{s: s, hubs: t.hubs}, nil
}

// closeHubs closes the other hubs' sessions.
func (t *mcpTools) closeHubs() {
	t.hubs.mu.Lock()
	defer t.hubs.mu.Unlock()
	for _, s := range t.hubs.s {
		s.close()
	}
	t.hubs.s = nil
}

// addHubTool registers a tool (addTool) whose worker arguments may name
// another hub: the call runs on that hub's tools.
func addHubTool[In, Out any](srv *mcp.Server, tool *mcp.Tool, t *mcpTools,
	h func(*mcpTools, context.Context, *mcp.CallToolRequest, In) (*mcp.CallToolResult, Out, error)) {
	addTool(srv, tool, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		var zero Out
		hub, err := stripHubArgs(&in)
		if err != nil {
			return nil, zero, err
		}
		tt := t
		if hub != "" {
			if tool.Name == "fleet_ui_open" {
				return nil, zero, fmt.Errorf("the tray shows hub %s: switch it to %s first (longarm hub use %s)", hubName, hub, hub)
			}
			if tt, err = t.forHub(hub); err != nil {
				return nil, zero, err
			}
		}
		res, out, err := h(tt, ctx, req, in)
		if hub != "" {
			qualifyWorkers(reflect.ValueOf(&out).Elem(), hub)
		}
		return res, out, err
	})
}

// stripHubArgs removes "@<hub>" from in's worker fields and returns that
// hub: "" when none names one other than the server's (also with
// --config-dir: no hubs then).
func stripHubArgs(in any) (string, error) {
	if hubName == "" || baseConfigDir == "" {
		return "", nil
	}
	hub, first := "", ""
	var walk func(v reflect.Value) error
	walk = func(v reflect.Value) error {
		for i := 0; i < v.NumField(); i++ {
			f, sf := v.Field(i), v.Type().Field(i)
			if sf.Anonymous && f.Kind() == reflect.Struct {
				if err := walk(f); err != nil {
					return err
				}
				continue
			}
			name, _, _ := strings.Cut(sf.Tag.Get("json"), ",")
			if f.Kind() != reflect.String || !hubFields[name] || !f.CanSet() {
				continue
			}
			spec, rest := f.String(), ""
			if name == "target" { // <worker>@<hub>:<port>
				at := strings.LastIndexByte(spec, '@')
				if c := strings.IndexByte(spec[max(at, 0):], ':'); at > 0 && c >= 0 {
					spec, rest = spec[:at+c], spec[at+c:]
				}
			}
			t, h, ok := client.SplitHubTarget(baseConfigDir, spec)
			if !ok {
				continue
			}
			if hub != "" && h != hub {
				return fmt.Errorf("%s and %s are on different hubs (%s, %s): one call works with one hub", first, f.String(), hub, h)
			}
			if hub == "" {
				hub, first = h, f.String()
			}
			f.SetString(t + rest)
		}
		return nil
	}
	v := reflect.ValueOf(in).Elem()
	if v.Kind() != reflect.Struct {
		return "", nil
	}
	if err := walk(v); err != nil {
		return "", err
	}
	if hub == hubName {
		return "", nil // the server's own hub
	}
	return hub, nil
}

// qualifyWorkers names the workers in out (fields "worker", "on", in
// structs and slices of them) "<worker>@<hub>".
func qualifyWorkers(v reflect.Value, hub string) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			qualifyWorkers(v.Elem(), hub)
		}
	case reflect.Slice:
		for i := 0; i < v.Len(); i++ {
			qualifyWorkers(v.Index(i), hub)
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			f, sf := v.Field(i), v.Type().Field(i)
			name, _, _ := strings.Cut(sf.Tag.Get("json"), ",")
			if f.Kind() == reflect.String && (name == "worker" || name == "on") && f.CanSet() {
				if s := f.String(); s != "" && !strings.Contains(s, "@") {
					f.SetString(s + "@" + hub)
				}
				continue
			}
			if f.CanSet() || sf.Anonymous {
				qualifyWorkers(f, hub)
			}
		}
	}
}

// ---------------------------------------------------------------- fleet_hubs

type hubsIn struct{}

type mcpHub struct {
	Name    string `json:"name"`
	Address string `json:"address,omitempty"`
	// Current: the hub this server works with by default (workers without
	// "@<hub>")
	Current  bool `json:"current"`
	SignedIn bool `json:"signed_in"`
}

type hubsOut struct {
	Hubs []mcpHub `json:"hubs"`
}

func (t *mcpTools) hubList(context.Context, *mcp.CallToolRequest, hubsIn) (*mcp.CallToolResult, hubsOut, error) {
	out := hubsOut{Hubs: []mcpHub{}}
	if hubName == "" || baseConfigDir == "" { // --config-dir: just that one
		out.Hubs = append(out.Hubs, mcpHub{Name: "", Address: t.s.cfg.Hub.Address, Current: true, SignedIn: t.s.dialer.Bundle().Leaf() != nil})
		return nil, out, nil
	}
	for _, h := range client.ListHubs(baseConfigDir) {
		_, err := os.Stat(filepath.Join(h.Dir, client.TLSDir, "node.crt"))
		out.Hubs = append(out.Hubs, mcpHub{Name: h.Name, Address: h.Address, Current: h.Name == hubName, SignedIn: err == nil})
	}
	return nil, out, nil
}
