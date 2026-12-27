//go:build !darwin

package stt

func readProcessResidentMB(int) int {
	return 0
}
