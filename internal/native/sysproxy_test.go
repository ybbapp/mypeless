package native

import (
	"net/url"
	"testing"
)

func TestParseScutilProxyAndResolve(t *testing.T) {
	sample := `<dictionary> {
  ExceptionsList : <array> {
    0 : *.local
    1 : 169.254/16
    2 : 192.168.0.0/16
    3 : 10/8
  }
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7890
  HTTPSProxy : 127.0.0.1
  SOCKSEnable : 1
  SOCKSPort : 7891
  SOCKSProxy : 127.0.0.1
}`
	cfg := parseScutilProxy(sample)
	if cfg.HTTPProxy != "http://127.0.0.1:7890" || cfg.HTTPSProxy != "http://127.0.0.1:7890" || cfg.SOCKSProxy != "socks5://127.0.0.1:7891" {
		t.Fatalf("unexpected parsed config: %+v", cfg)
	}

	u, _ := url.Parse("https://mypeless.ybbapp.com/api/health")
	got, err := cfg.resolve(u)
	if err != nil || got == nil || got.String() != "http://127.0.0.1:7890" {
		t.Fatalf("expected https proxy, got %v err=%v", got, err)
	}

	wssURL, _ := url.Parse("wss://mypeless.ybbapp.com/ws")
	got, err = cfg.resolve(wssURL)
	if err != nil || got == nil || got.String() != "http://127.0.0.1:7890" {
		t.Fatalf("expected wss to use https proxy, got %v err=%v", got, err)
	}

	for _, bypass := range []string{
		"http://localhost:8080/ws",
		"http://127.0.0.1:8080/ws",
		"http://mac.local:8080/ws",
		"ws://192.168.1.50:9000/cluster",
		"ws://10.0.0.4:9000/cluster",
	} {
		bu, _ := url.Parse(bypass)
		if got, err := cfg.resolve(bu); err != nil || got != nil {
			t.Fatalf("expected %s to bypass proxy, got %v err=%v", bypass, got, err)
		}
	}
}

func TestParseWindowsProxy(t *testing.T) {
	cfg := parseWindowsProxy("http=127.0.0.1:7890;https=127.0.0.1:7890;socks=127.0.0.1:7891", "localhost;127.*;192.168.*;<local>")
	if cfg.HTTPProxy != "http://127.0.0.1:7890" || cfg.SOCKSProxy != "socks5://127.0.0.1:7891" {
		t.Fatalf("unexpected windows proxy: %+v", cfg)
	}
	u, _ := url.Parse("https://api.github.com/repos/ybbapp/mypeless/releases")
	got, err := cfg.resolve(u)
	if err != nil || got == nil || got.String() != "http://127.0.0.1:7890" {
		t.Fatalf("expected windows https proxy, got %v err=%v", got, err)
	}
	lan, _ := url.Parse("ws://192.168.31.10:8765/cluster")
	if got, err := cfg.resolve(lan); err != nil || got != nil {
		t.Fatalf("expected LAN to bypass windows proxy, got %v err=%v", got, err)
	}
}
