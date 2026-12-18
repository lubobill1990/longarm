//go:build !windows && !darwin && (!linux || android)

package vdisplay

func enable(Mode) (string, error) { return "", ErrUnsupported }
func resize(Mode) (string, error) { return "", ErrUnsupported }
func disable() error              { return ErrUnsupported }
func remove() error               { return ErrUnsupported }
func supported() bool             { return false }
func attached() string            { return "" }
func headless() bool              { return false }
func persistent() bool            { return false }
func sole(bool) error             { return nil }
