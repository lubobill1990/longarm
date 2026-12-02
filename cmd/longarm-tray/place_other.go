//go:build (darwin && cgo) || (linux && cgo && traynative)

package main

import "github.com/wailsapp/wails/v3/pkg/application"

// placePopup: Windows only (place_windows.go); elsewhere Wails'
// PositionWindow places the popup.
func placePopup(*application.WebviewWindow) bool { return false }
