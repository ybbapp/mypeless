package phonemic

import "testing"

func TestParsePlatformUUID(t *testing.T) {
	output := `+-o Mac  <class IOPlatformExpertDevice>
    "IOPlatformSerialNumber" = "ignored"
    "IOPlatformUUID" = "  12345678-1234-abcd-abcd-123456789abc  "
`
	if id, err := parsePlatformUUID(output); err != nil || id != "12345678-1234-ABCD-ABCD-123456789ABC" {
		t.Fatal("could not parse and normalize the quoted platform UUID")
	}
	for _, invalid := range []string{`"UUID" = "ignored"`, `"IOPlatformUUID" = " "`, `"IOPlatformUUID" = unquoted`} {
		if id, err := parsePlatformUUID(invalid); err == nil || id != "" {
			t.Fatal("accepted invalid ioreg output")
		}
	}
}
