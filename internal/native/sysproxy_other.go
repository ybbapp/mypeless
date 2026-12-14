//go:build !darwin && !windows

package native

func loadSystemProxyConfig() systemProxyConfig {
	return systemProxyConfig{}
}
