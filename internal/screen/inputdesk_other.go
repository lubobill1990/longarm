//go:build !windows

package screen

// SecureDesktop: Windows' secure desktop (see inputdesk_windows.go); none
// elsewhere.
func SecureDesktop() bool { return false }

// PrimaryDisplay: only Windows moves the stream to it (SecureDesktop).
func PrimaryDisplay() int { return -1 }
