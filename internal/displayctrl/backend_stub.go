//go:build !darwin || ios

package displayctrl

func platform() backend { return nil }
