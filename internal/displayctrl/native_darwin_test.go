//go:build darwin && !ios

package displayctrl

import "testing"

func TestSymbolResolutionOnly(t *testing.T) {
	if createUUID == nil || online == nil || active == nil || configure == nil || addCallback == nil || removeCallback == nil {
		t.Fatal("missing topology bindings")
	}
	if setMode == nil || duplicates == 0 || currentMode == nil || allModes == nil {
		t.Fatal("missing mode bindings")
	}
	if deviceInfo == nil || iterate == nil || defaultKey == 0 || waitKey == 0 || setCustom == nil || factoryKey == 0 || factoryURL == 0 || displayClass == 0 {
		t.Fatal("missing ColorSync bindings")
	}
	if getBrightness == nil || setBrightness == nil || readTable == nil || writeTable == nil {
		t.Fatal("missing brightness bindings")
	}
	if displayInfo == nil || createAV == nil || writeI2C == nil || readI2C == nil {
		t.Log("optional DDC channel unavailable")
	}
}
