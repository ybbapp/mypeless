//go:build darwin

package phonemic

import "testing"

func TestLoadDNSSDAPIAndRegister(t *testing.T) {
	api, err := loadDNSSDAPI()
	if err != nil {
		t.Fatalf("loadDNSSDAPI: %v", err)
	}
	if api.register == nil || api.deallocate == nil {
		t.Fatal("expected DNSServiceRegister and DNSServiceRefDeallocate")
	}
	stop := registerBonjour("mypeless-test", 19499)
	stop()
}
