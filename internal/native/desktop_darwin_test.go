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
