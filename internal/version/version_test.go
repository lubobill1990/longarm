package version

import "testing"

func TestMultiHubOn(t *testing.T) {
	defer func(v string) { MultiHub = v }(MultiHub)
	for v, want := range map[string]bool{"": true, "1": true, "on": true, "true": true,
		"0": false, "off": false, "OFF": false, " false ": false, "no": false} {
		MultiHub = v
		if got := MultiHubOn(); got != want {
			t.Errorf("MultiHub=%q: MultiHubOn() = %v, want %v", v, got, want)
		}
	}
}
