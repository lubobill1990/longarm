package mobile

import "testing"

// The page names where a file goes below the home folder; nothing above it.
func TestUploadPath(t *testing.T) {
	for p, want := range map[string]string{
		"Downloads/a.jpg":        "Downloads/a.jpg",
		`.longarm\phone\b.png`:   ".longarm/phone/b.png",
		"Downloads/./x/../c.txt": "Downloads/c.txt",
		"":                       "",
		"/etc/passwd":            "",
		"~/x":                    "",
		`C:\Windows\x`:           "",
		"../x":                   "",
		"Downloads/../../x":      "",
		"..":                     "",
	} {
		got, err := uploadPath(p)
		if want == "" {
			if err == nil {
				t.Errorf("%q: %q, want refused", p, got)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", p, got, err, want)
		}
	}
}
