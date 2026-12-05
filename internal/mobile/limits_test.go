package mobile

import "testing"

// The limits come from the prefs; each quality message carries them with the preset.
func TestDeskLimits(t *testing.T) {
	if h, k := limitsOf(map[string]string{"deskHeight": "720", "deskKbps": "2000"}); h != 720 || k != 2000 {
		t.Errorf("limits %d %d", h, k)
	}
	if h, k := limitsOf(map[string]string{"deskHeight": "x", "deskKbps": "-5"}); h != 0 || k != 0 {
		t.Errorf("bad prefs: %d %d", h, k)
	}
	d := &Desktop{}
	if d.qualityLocked() != nil {
		t.Error("nothing asked: no quality")
	}
	d.preset, d.kbps = "auto", 1000
	if q := d.qualityLocked(); q.GetPreset() != "auto" || q.GetMaxKbps() != 1000 || q.GetMaxHeight() != 0 {
		t.Errorf("quality %v", q)
	}
}
