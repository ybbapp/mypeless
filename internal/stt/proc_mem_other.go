//go:build !darwin

package stt

func readProcessMemoryMB(int) (int, int) {
	return 0, 0
}
