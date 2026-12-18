package domain

import (
	"encoding/json"
	"testing"
)

func TestRequirements(t *testing.T) {
	status := PermissionObservation{DeviceAvailable: true, EngineReady: true}
	status.Microphone = PermissionGranted
	status.SpeechRecognition = PermissionDenied
	for _, engine := range []STTProvider{"", STTAppleSpeech, STTSGLangOmni, STTOMLX, STTOpenAI, STTDeepgram, STTAssemblyAI, STTAliyun, STTVolcengine} {
		r := Requirements(ActionTrial, engine, "", IntentLater, status, ListenerHealth{})
		apple := engine == "" || engine == STTAppleSpeech
		if apple && (r.Next != NextSettings || r.BlockedBy != PermissionSpeechRecognition) || !apple && r.Next != NextReady {
			t.Errorf("%q: %+v", engine, r)
		}
	}
	for state, next := range map[PermissionState]PermissionNext{PermissionUnknown: NextCheck, PermissionNotDetermined: NextRequest, PermissionDenied: NextSettings, PermissionRestricted: NextRestricted, PermissionUnavailable: NextUnavailable, PermissionGranted: NextReady} {
		status.Microphone = state
		status.ScreenRecording = state
		for _, action := range []PermissionAction{ActionMonitor, ActionScreenShare} {
			r := Requirements(action, "", "", "", status, ListenerHealth{})
			if r.Next != next || len(r.Required) != 1 {
				t.Errorf("%v %v: %+v", action, state, r)
			}
		}
	}
	status.DeviceAvailable = false
	if r := Requirements(ActionTrial, "", "", "", status, ListenerHealth{}); r.Next != NextSettings || r.BlockedBy != "" {
		t.Fatal(r)
	}
	status.Accessibility = PermissionDenied
	for _, requested := range []bool{false, true} {
		status.AXRequested = requested
		r := Requirements(ActionInsertOrSelect, "", "", "", status, ListenerHealth{})
		if r.BlockedBy != PermissionAccessibility || (r.Next == NextSettings) != requested {
			t.Fatal(r)
		}
	}
}

func TestGlobalRequirements(t *testing.T) {
	var status PermissionObservation
	global := func(health ListenerHealth) Requirement {
		return Requirements(ActionGlobalDictation, "", OutputAuto, IntentEnabled, status, health)
	}
	for _, intent := range []FeatureIntent{"", IntentLater, IntentUnselected} {
		if r := Requirements(ActionGlobalDictation, "", "", intent, status, ListenerHealth{}); r.Next != NextSkipped || r.NeedsListener {
			t.Fatal(r)
		}
	}
	for _, ax := range []PermissionState{PermissionGranted, PermissionDenied} {
		for _, listen := range []PermissionState{PermissionGranted, PermissionDenied} {
			status.Accessibility, status.InputMonitoring = ax, listen
			if r := Requirements(ActionGlobalDictation, "", OutputClipboardOnly, IntentEnabled, status, ListenerHealth{Active: true}); r.Next != NextReady {
				t.Fatal(r)
			}
			for failure, want := range map[ListenerFailure]PermissionNext{"": NextProbe, TapCreateFailed: NextRetry, TapDisabled: NextRetry, TapSourceFailed: NextRetry, TapTimeout: NextRetry, TapLoopExited: NextRetry} {
				if ax != PermissionGranted || (listen == PermissionDenied && (failure == TapCreateFailed || failure == TapDisabled)) {
					want = NextRequest
				}
				if r := global(ListenerHealth{Failure: failure}); r.Next != want {
					t.Errorf("%s %s %s: %+v", ax, listen, failure, r)
				}
			}
			if r := global(ListenerHealth{Active: true}); (r.Next == NextReady) != (ax == PermissionGranted) {
				t.Fatal(r)
			}
		}
	}
	status.Accessibility = PermissionGranted
	status.ListenRequested = true
	if r := global(ListenerHealth{Failure: TapDisabled}); r.Next != NextSettings || r.BlockedBy != PermissionInputMonitoring {
		t.Fatal(r)
	}
	if r := global(ListenerHealth{Active: true, Verifying: true}); r.Next != NextVerify {
		t.Fatal(r)
	}
}

func TestGlobalIntentMigration(t *testing.T) {
	for raw, want := range map[string]FeatureIntent{
		`{}`:                                     IntentUnselected,
		`{"onboardingComplete":true}`:            IntentEnabled,
		`{"hotkeys":{"bindings":[{"key":"K"}]}}`: IntentEnabled,
		`{"onboardingComplete":true,"globalDictation":"later"}`:      IntentLater,
		`{"onboardingComplete":true,"globalDictation":"unselected"}`: IntentUnselected,
	} {
		s := DefaultSettings()
		if err := json.Unmarshal([]byte(raw), &s); err != nil || s.GlobalDictation != want {
			t.Fatalf("%s: %s %v", raw, s.GlobalDictation, err)
		}
		data, _ := json.Marshal(s)
		var got Settings
		if err := json.Unmarshal(data, &got); err != nil || got.GlobalDictation != want {
			t.Fatal(string(data), err)
		}
	}
}
func TestPhoneTrialPermissions(t *testing.T) {
	st := PermissionObservation{DeviceAvailable: true, EngineReady: true, TrialPhoneMic: true, PermissionStatus: PermissionStatus{Microphone: PermissionDenied, SpeechRecognition: PermissionDenied}}
	check := func(action PermissionAction, provider STTProvider, want Permission) {
		t.Helper()
		if got := Requirements(action, provider, "", "", st, ListenerHealth{}).BlockedBy; got != want {
			t.Fatalf("%s %s blocked by %q, want %q", action, provider, got, want)
		}
	}
	check(ActionMonitor, STTAppleSpeech, PermissionMicrophone)
	check(ActionTrial, STTAppleSpeech, PermissionSpeechRecognition)
	check(ActionTrial, STTOpenAI, "")
	st.SpeechRecognition = PermissionGranted
	check(ActionTrial, STTAppleSpeech, "")
	st.TrialPhoneMic = false
	check(ActionTrial, STTAppleSpeech, PermissionMicrophone)
}
