package pipeline

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "mypeless-pipeline-test-home-*")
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
