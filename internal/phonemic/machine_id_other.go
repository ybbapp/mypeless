//go:build !darwin && !windows

package phonemic

import (
	"errors"
	"os"
	"strings"
)

func readMachineID() (string, error) {
	for _, path := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		data, err := os.ReadFile(path)
		if id := strings.TrimSpace(string(data)); err == nil && id != "" {
			return id, nil
		}
	}
	return "", errors.New("machine identifier not found")
}
