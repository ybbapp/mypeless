//go:build !darwin

package native

func IsFullScreenOrPresenting() bool { return false }
