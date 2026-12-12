package phonemic

import (
	"errors"
	"os/exec"
	"strings"
)

func readMachineID() (string, error) {
	output, err := exec.Command("/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
	if err != nil {
		return "", errors.New("could not read platform UUID")
	}
	return parsePlatformUUID(string(output))
}

func parsePlatformUUID(output string) (string, error) {
	for line := range strings.SplitSeq(output, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != `"IOPlatformUUID"` {
			continue
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			id := strings.ToUpper(strings.TrimSpace(value[1 : len(value)-1]))
			if id != "" && !strings.Contains(id, `"`) {
				return id, nil
			}
		}
	}
	return "", errors.New("platform UUID not found")
}
