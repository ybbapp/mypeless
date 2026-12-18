package native

import (
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestFrameworkBindingsAndNSString(t *testing.T) {
	a, err := loadMacAPI()
	if err != nil {
		t.Fatal(err)
	}
	defer autoreleasePool()()
	if got := goString(a.axPromptKey); got != "AXTrustedCheckOptionPrompt" {
		t.Fatalf("unexpected accessibility prompt key %q", got)
	}
	for _, want := range []string{"", "hello\x00世界"} {
		if got := goString(nsString(want)); got != want {
			t.Fatalf("NSString round trip = %q, want %q", got, want)
		}
	}
}

func TestAuthorizationStatusEnums(t *testing.T) {
	for _, tt := range []struct {
		p    domain.Permission
		want []domain.PermissionState
	}{
		{domain.PermissionMicrophone, []domain.PermissionState{
			domain.PermissionNotDetermined, domain.PermissionRestricted, domain.PermissionDenied, domain.PermissionGranted,
		}},
		{domain.PermissionSpeechRecognition, []domain.PermissionState{
			domain.PermissionNotDetermined, domain.PermissionDenied, domain.PermissionRestricted, domain.PermissionGranted,
		}},
	} {
		for raw, expected := range tt.want {
			if got := authorizationState(tt.p, raw); got != expected {
				t.Errorf("%s status %d = %q, want %q", tt.p, raw, got, expected)
			}
		}
	}
}

func TestMacAPISecureInputAndMarkerBindings(t *testing.T) {
	a, err := loadMacAPI()
	if err != nil {
		t.Fatal(err)
	}
	if a.setInt == nil || a.isSecureEventInput == nil ||
		a.numberTypeID == nil || a.numberValue == nil ||
		a.axMarkerTypeID == nil || a.axMarkerStart == nil || a.axMarkerEnd == nil ||
		a.axMarkerBytePtr == nil || a.axMarkerLength == nil {
		t.Fatal("expected Carbon SecureInput, CGEventSetIntegerValueField, CFNumber, and AXTextMarker bindings to load")
	}
	// Read-only probe must not panic or fail under CGO_ENABLED=0.
	_ = (&macDesktop{api: a}).secureInputEnabled()
}

func TestPostKeyTagsEventsWithSelfInjectedMarker(t *testing.T) {
	type tagged struct {
		ev    uintptr
		field uint32
		value int64
	}
	var tags []tagged
	var posted []uintptr
	d := &macDesktop{api: &macAPI{
		axTrusted: func() bool { return true },
		createKey: func(_ uintptr, _ uint16, down bool) uintptr {
			if down {
				return 101
			}
			return 102
		},
		release:  func(uintptr) {},
		setFlags: func(uintptr, uint64) {},
		setInt: func(ev uintptr, field uint32, value int64) {
			tags = append(tags, tagged{ev: ev, field: field, value: value})
		},
		postToPID: func(_ int32, ev uintptr) {
			posted = append(posted, ev)
		},
	}}
	if err := d.paste(42); err != nil {
		t.Fatal(err)
	}
	wantTags := []tagged{
		{ev: 101, field: cgEventSourceUserData, value: domain.InjectedEventMarker},
		{ev: 102, field: cgEventSourceUserData, value: domain.InjectedEventMarker},
	}
	if len(tags) != len(wantTags) || tags[0] != wantTags[0] || tags[1] != wantTags[1] {
		t.Fatalf("tags = %+v, want %+v", tags, wantTags)
	}
	if len(posted) != 2 || posted[0] != 101 || posted[1] != 102 {
		t.Fatalf("posted = %v, want [101 102]", posted)
	}
}
