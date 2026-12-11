//go:build windows

package screen

import "testing"

// This machine's desktop (Default, not the secure one) and its primary
// display; a CI runner has no display: only what is there is checked.
func TestSecureDesktopAndPrimary(t *testing.T) {
	if SecureDesktop() {
		t.Log("the input desktop is not Default (locked, or no access)")
	}
	ds, err := Displays()
	if err != nil || len(ds) == 0 {
		t.Skip("no displays")
	}
	p := PrimaryDisplay()
	if p < 0 || p >= len(ds) || ds[p].X != 0 || ds[p].Y != 0 {
		t.Fatalf("primary %d of %+v", p, ds)
	}
}
