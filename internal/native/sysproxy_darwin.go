//go:build darwin

package native

import (
	"context"
	"os/exec"
	"time"
)

func loadSystemProxyConfig() systemProxyConfig {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		return systemProxyConfig{}
	}
	return parseScutilProxy(string(out))
}
