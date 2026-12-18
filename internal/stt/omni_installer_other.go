//go:build !darwin

package stt

func removeQuarantine(string) error { return nil }

func detectTotalRAMBytes() uint64 { return 0 }
