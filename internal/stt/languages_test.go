package stt

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestSpeechLanguageSelection(t *testing.T) {
	for _, test := range []struct {
		name   string
		config domain.STTConfig
		cloud  string
		apple  string
	}{
		{"default", domain.STTConfig{}, "", ""},
		{"explicit", domain.STTConfig{Language: "en", Languages: []string{"zh", "ja"}}, "", "en-US"},
		{"single preference", domain.STTConfig{Languages: []string{"zh-Hant"}}, "zh-Hant", "zh-TW"},
		{"auto", domain.STTConfig{Language: " AUTO ", Languages: []string{"ja"}}, "", "ja-JP"},
		{"multi", domain.STTConfig{Language: "multi", Languages: []string{"zh", "en"}}, "", "zh-CN"},
		{"multiple preferences", domain.STTConfig{Languages: []string{"en", "zh"}}, "", "en-US"},
		{"invalid preference", domain.STTConfig{Language: "auto", Languages: []string{"multi"}}, "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			assertField(t, "cloud language", cloudLanguage(test.config), test.cloud)
			assertField(t, "Apple locale", appleRecognitionLocale(test.config), test.apple)
		})
	}
}

func TestCloudLanguageRequests(t *testing.T) {
	for _, test := range []struct {
		name        string
		language    string
		preferences []string
		model       string
		deepgram    string
		detect      string
		fixed       bool
	}{
		{name: "default Nova-3", deepgram: "multi"},
		{name: "auto Nova-3", language: "auto", model: "nova-3", deepgram: "multi"},
		{name: "multi Nova-2", language: "multi", model: "nova-2", deepgram: "multi"},
		{name: "older model detects", language: "multi", model: "base", detect: "true"},
		{name: "automatic with multiple preferences", language: "en-US", preferences: []string{"en-US", "zh-CN"}, deepgram: "multi"},
		{name: "single preference", preferences: []string{"en-US"}, deepgram: "en-US", fixed: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, provider := range []domain.STTProvider{
				domain.STTOpenAI, domain.STTDeepgram, domain.STTAssemblyAI, domain.STTAliyun, domain.STTVolcengine,
			} {
				t.Run(string(provider), func(t *testing.T) {
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						checkCloudLanguageRequest(t, w, r, provider, test.fixed, test.deepgram, test.detect)
					}))
					defer server.Close()
					opts := testOptions(server.URL)
					opts.Config.Language = test.language
					opts.Config.Languages = test.preferences
					if provider == domain.STTDeepgram {
						opts.Config.Model = test.model
						opts.Config.BaseURL += "/v1/listen?language=stale&detect_language=stale"
					}
					engine := cloudProvider(t, provider, secretKey, WithHTTPClient(server.Client()))
					language := ""
					if test.fixed {
						language = "en-US"
					}
					checkTranscript(t, engine, opts, language)
				})
			}
		})
	}
}

func checkCloudLanguageRequest(t *testing.T, w http.ResponseWriter, r *http.Request, provider domain.STTProvider, fixed bool, deepgram, detect string) {
	t.Helper()
	check := func(value string, present bool, expected string) {
		t.Helper()
		if fixed {
			assertField(t, "language", value, expected)
		} else if present {
			t.Errorf("automatic request includes a fixed language: %q", value)
		}
	}
	switch provider {
	case domain.STTOpenAI:
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer r.MultipartForm.RemoveAll()
		_, present := r.MultipartForm.Value["language"]
		check(r.FormValue("language"), present, "en")
		fmt.Fprint(w, `{"text":"Hello Mypeless"}`)
	case domain.STTDeepgram:
		query := r.URL.Query()
		assertField(t, "language", query.Get("language"), deepgram)
		assertField(t, "detect_language", query.Get("detect_language"), detect)
		fmt.Fprint(w, `{"results":{"channels":[{"alternatives":[{"transcript":"Hello Mypeless"}]}]}}`)
	case domain.STTAssemblyAI:
		if r.URL.Path == "/v2/upload" {
			fmt.Fprint(w, `{"upload_url":"https://uploads.example.invalid/audio.wav"}`)
			return
		}
		job := readJSON[map[string]any](t, r.Body)
		value, present := job["language_code"]
		check(fmt.Sprint(value), present, "en_us")
		if detection, _ := job["language_detection"].(bool); detection == fixed {
			t.Errorf("language_detection = %t, want %s", detection, strconv.FormatBool(!fixed))
		}
		fmt.Fprint(w, `{"status":"completed","text":"Hello Mypeless"}`)
	case domain.STTAliyun:
		payload := readJSON[struct {
			Parameters struct {
				ASROptions map[string]any `json:"asr_options"`
			} `json:"parameters"`
		}](t, r.Body)
		value, present := payload.Parameters.ASROptions["language"]
		check(fmt.Sprint(value), present, "en")
		fmt.Fprint(w, `{"output":{"choices":[{"message":{"content":[{"text":"Hello Mypeless"}]}}]}}`)
	case domain.STTVolcengine:
		payload := readJSON[struct{ Audio map[string]any }](t, r.Body)
		value, present := payload.Audio["language"]
		check(fmt.Sprint(value), present, "en-US")
		w.Header().Set("X-Api-Status-Code", "20000000")
		fmt.Fprint(w, `{"result":{"text":"Hello Mypeless"}}`)
	}
}
