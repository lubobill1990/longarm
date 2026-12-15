//go:build !darwin

package screen

// RequestAccess: only macOS asks for permissions (access_darwin.go).
func RequestAccess() (screenOK, inputOK bool) { return true, true }

// AccessGranted: only macOS asks (access_darwin.go).
func AccessGranted() (screenOK, inputOK bool) { return true, true }
