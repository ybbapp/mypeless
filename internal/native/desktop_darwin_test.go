package native

import (
	"errors"
	"slices"
	"testing"

	"github.com/ebitengine/purego/objc"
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

func TestPeekActiveAppPreservesSavedFocus(t *testing.T) {
	if _, err := loadMacAPI(); err != nil {
		t.Fatal(err)
	}
	var nextHandle uintptr = 0x1000
	var released []uintptr
	saved := appFocus{
		pid:        4242,
		window:     0x100,
		element:    0x200,
		selection:  axRange{location: 3, length: 2},
		knownRange: true,
		token:      "saved-7",
	}
	d := &macDesktop{
		focus: &focusState{saved: saved, sequence: 7},
		api: &macAPI{
			axTrusted:   func() bool { return true },
			axCreateApp: func(int32) uintptr { nextHandle++; return nextHandle },
			axTimeout:   func(uintptr, float32) int32 { return 0 },
			axCopy: func(_ uintptr, _ objc.ID, out *uintptr) int32 {
				nextHandle++
				*out = nextHandle
				return 0
			},
			equal:   func(a, b uintptr) bool { return a == b },
			release: func(ref uintptr) { released = append(released, ref) },
		},
	}
	b := &bridge{platform: func() (desktop, error) { return d, nil }}

	for i := range 2 {
		got, err := b.PeekActiveApp(t.Context())
		if errors.Is(err, domain.ErrNotFound) {
			t.Skip("no frontmost macOS application in this environment")
		}
		if err != nil {
			t.Fatalf("PeekActiveApp #%d error: %v", i+1, err)
		}
		if got.TargetToken != "" {
			t.Fatalf("PeekActiveApp #%d unexpectedly returned token %q for unrelated focus", i+1, got.TargetToken)
		}
	}

	if d.focus.saved != saved || d.focus.sequence != 7 {
		t.Fatalf("saved focus mutated: got saved=%+v seq=%d, want saved=%+v seq=7", d.focus.saved, d.focus.sequence, saved)
	}
	if slices.Contains(released, saved.element) || slices.Contains(released, saved.window) {
		t.Fatalf("PeekActiveApp released saved focus handles: %v", released)
	}
	if len(released) != 6 {
		t.Fatalf("expected 6 temporary AX handles released across 2 peeks, got %d (%v)", len(released), released)
	}
}
