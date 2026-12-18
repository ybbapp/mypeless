package stt

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("MYPELESS_TEST_CLI") != "yes" {
		home, err := os.MkdirTemp("", "mypeless-stt-test-home-*")
		if err != nil {
			panic(err)
		}
		_ = os.Setenv("HOME", home)
		_ = os.Unsetenv("MYPELESS_DB_PATH")
		_ = os.Unsetenv("MYPELESS_SYNC_DIR")
		code := m.Run()
		_ = os.RemoveAll(home)
		os.Exit(code)
	}
	os.Exit(m.Run())
}
