//go:build !windows && ((darwin && cgo) || (linux && cgo && traynative))

package main

import "unsafe"

// windowLeft: only checked on Windows (see replace).
func windowLeft(unsafe.Pointer) bool { return false }
