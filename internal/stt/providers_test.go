package stt

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ybbapp/mypeless/internal/domain"
)

func assertField(t *testing.T, name, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %q, want %q", name, got, want)
	}
}

func assertRoute(t *testing.T, r *http.Request, method, path string) {
	t.Helper()
	assertField(t, "method", r.Method, method)
	assertField(t, "path", r.URL.Path, path)
}

func readBody(t *testing.T, body io.Reader) []byte {
	t.Helper()
	data, err := io.ReadAll(body)
	if err != nil {
		t.Error(err)
	}
	return data
}

func readJSON[T any](t *testing.T, body io.Reader) T {
	t.Helper()
	var decoded T
	if err := json.NewDecoder(body).Decode(&decoded); err != nil {
		t.Errorf("read request JSON: %v", err)
	}
	return decoded
}

func checkTranscript(t *testing.T, engine domain.STTEngine, opts domain.TranscribeOptions, lang string) {
	t.Helper()
	got, err := engine.Transcribe(t.Context(), testAudio(), opts)
	if want := (domain.Transcription{Text: "Hello Mypeless", Language: lang}); err != nil || got != want {
		t.Fatalf("Transcribe = %+v, %v, want %+v", got, err, want)
	}
}

func TestOpenAITranscriptionAndProbe(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assertField(t, "authorization", r.Header.Get("Authorization"), "Bearer "+secretKey)
		if r.Method == http.MethodGet {
			assertRoute(t, r, "GET", "/compatible/v1/models")
			fmt.Fprint(w, `{"data":[]}`)
			return
		}
		assertRoute(t, r, "POST", "/compatible/v1/audio/transcriptions")
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse transcription form: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer r.MultipartForm.RemoveAll()
		assertField(t, "model", r.FormValue("model"), "gpt-4o-mini-transcribe")
		assertField(t, "language", r.FormValue("language"), "en")
		assertField(t, "prompt", r.FormValue("prompt"), "Mypeless, Go Tools")
		assertField(t, "format", r.FormValue("response_format"), "json")
		file, info, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer file.Close()
		assertField(t, "audio type", info.Header.Get("Content-Type"), "audio/wav")
		checkWAVHeader(t, readBody(t, file))
		fmt.Fprint(w, `{"text":" Hello Mypeless "}`)
	}))
	defer server.Close()

	engine := NewOpenAI(testSecrets{secretID: secretKey}, WithHTTPClient(server.Client()))
	opts := testOptions(server.URL + "/compatible/v1/audio/transcriptions")
	opts.Config.Model = "gpt-4o-mini-transcribe"
	checkTranscript(t, engine, opts, "en-US")
	if err := engine.TestConnection(t.Context(), opts.Config); err != nil {
		t.Fatal(err)
	}
}

func TestOpenAILoopbackWithoutCredentials(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assertField(t, "authorization", r.Header.Get("Authorization"), "")
		if r.Method == http.MethodGet {
			assertRoute(t, r, "GET", "/v1/models")
			return
		}
		assertRoute(t, r, "POST", "/v1/audio/transcriptions")
		assertField(t, "model", r.FormValue("model"), "whisper-1")
		assertField(t, "auto-detect language", r.FormValue("language"), "")
		fmt.Fprint(w, `{"text":"Hello Mypeless","language":"en"}`)
	}))
	defer server.Close()

	engine := NewOpenAI(nil, WithHTTPClient(server.Client()))
	for _, host := range []string{server.URL, strings.Replace(server.URL, "127.0.0.1", "localhost", 1)} {
		opts := domain.TranscribeOptions{Config: domain.STTConfig{BaseURL: host + "/v1"}}
		checkTranscript(t, engine, opts, "en")
		if err := engine.TestConnection(t.Context(), opts.Config); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDeepgramTranscriptionAndProbe(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assertField(t, "authorization", r.Header.Get("Authorization"), "Token "+secretKey)
		if r.Method == http.MethodGet {
			assertRoute(t, r, "GET", "/v1/projects")
			fmt.Fprint(w, `{"projects":[]}`)
			return
		}
		assertRoute(t, r, "POST", "/v1/listen")
		assertField(t, "content type", r.Header.Get("Content-Type"), "audio/wav")
		checkWAVHeader(t, readBody(t, r.Body))
		query := r.URL.Query()
		assertField(t, "smart format", query.Get("smart_format"), "true")
		assertField(t, "punctuate", query.Get("punctuate"), "true")
		model, hint := query.Get("model"), "keyterm"
		switch model {
		case "nova-3":
			assertField(t, "language", query.Get("language"), "en-US")
			assertField(t, "detect language", query.Get("detect_language"), "")
		case "nova-2":
			assertField(t, "language", query.Get("language"), "")
			assertField(t, "detect language", query.Get("detect_language"), "true")
			hint = "keywords"
		default:
			t.Errorf("unexpected Deepgram model %q", model)
		}
		if !slices.Equal(query[hint], []string{"Mypeless", "Go Tools"}) {
			t.Errorf("vocabulary = %v", query[hint])
		}
		fmt.Fprint(w, `{"results":{"channels":[{"detected_language":"en","alternatives":[{"transcript":"Hello Mypeless"}]}]}}`)
	}))
	defer server.Close()

	engine := NewDeepgram(testSecrets{secretID: secretKey}, WithHTTPClient(server.Client()))
	opts := testOptions(server.URL + "/v1/listen")
	checkTranscript(t, engine, opts, "en")
	opts.Config.Model, opts.Config.Language = "nova-2", ""
	checkTranscript(t, engine, opts, "en")
	if err := engine.TestConnection(t.Context(), opts.Config); err != nil {
		t.Fatal(err)
	}
}

type testAssemblyBody struct {
	AudioURL          string   `json:"audio_url"`
	SpeechModels      []string `json:"speech_models"`
	LanguageCode      string   `json:"language_code"`
	LanguageDetection bool     `json:"language_detection"`
	WordBoost         []string `json:"word_boost"`
	KeytermsPrompt    []string `json:"keyterms_prompt"`
}

func TestAssemblyAITranscriptionAndProbe(t *testing.T) {
	var calls []string
	var callsMutex sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assertField(t, "authorization", r.Header.Get("Authorization"), secretKey)
		callsMutex.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		callCount := len(calls)
		callsMutex.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "POST /v2/upload":
			assertField(t, "content type", r.Header.Get("Content-Type"), "application/octet-stream")
			checkWAVHeader(t, readBody(t, r.Body))
			fmt.Fprint(w, `{"upload_url":"https://uploads.example.invalid/private.wav"}`)
		case "POST /v2/transcript":
			job := readJSON[testAssemblyBody](t, r.Body)
			assertField(t, "audio URL", job.AudioURL, "https://uploads.example.invalid/private.wav")
			if job.LanguageDetection {
				if !slices.Equal(job.SpeechModels, []string{"assemblyai-stt-3-7"}) ||
					!slices.Equal(job.KeytermsPrompt, []string{"Mypeless", "Go Tools"}) || len(job.WordBoost) != 0 {
					t.Errorf("model = %v, keyterms prompt = %v, word boost = %v", job.SpeechModels, job.KeytermsPrompt, job.WordBoost)
				}
				assertField(t, "auto language", job.LanguageCode, "")
				fmt.Fprint(w, `{"id":"job-auto","status":"processing"}`)
			} else {
				if !slices.Equal(job.SpeechModels, []string{"universal-2"}) ||
					!slices.Equal(job.WordBoost, []string{"Mypeless", "Go Tools"}) || len(job.KeytermsPrompt) != 0 {
					t.Errorf("model = %v, word boost = %v, keyterms prompt = %v", job.SpeechModels, job.WordBoost, job.KeytermsPrompt)
				}
				assertField(t, "language", job.LanguageCode, "en_us")
				fmt.Fprint(w, `{"id":"job-local","status":"queued"}`)
			}
		case "GET /v2/transcript/job-auto":
			fmt.Fprint(w, `{"status":"completed","text":"Hello Mypeless","language_code":"en"}`)
		case "GET /v2/transcript/job-local":
			if callCount == 3 {
				fmt.Fprint(w, `{"status":"processing"}`)
				return
			}
			fmt.Fprint(w, `{"status":"completed","text":"Hello Mypeless","language_code":"en_us"}`)
		case "GET /v2/transcript":
			assertField(t, "probe list size", r.URL.Query().Get("limit"), "1")
			fmt.Fprint(w, `{"transcripts":[]}`)
		default:
			t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	engine := NewAssemblyAI(testSecrets{secretID: secretKey}, WithHTTPClient(server.Client()), WithAssemblyAIPollInterval(time.Millisecond))
	opts := testOptions(server.URL + "/v2/transcript")
	checkTranscript(t, engine, opts, "en-US")
	opts.Config.Model, opts.Config.Language = "assemblyai-stt-3-7", ""
	checkTranscript(t, engine, opts, "en")
	if err := engine.TestConnection(t.Context(), opts.Config); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"POST /v2/upload", "POST /v2/transcript", "GET /v2/transcript/job-local", "GET /v2/transcript/job-local",
		"POST /v2/upload", "POST /v2/transcript", "GET /v2/transcript/job-auto", "GET /v2/transcript",
	}
	callsMutex.Lock()
	defer callsMutex.Unlock()
	if !slices.Equal(calls, want) {
		t.Errorf("AssemblyAI HTTP flow = %v, want %v", calls, want)
	}
}

func TestAssemblyAIPollWaitCancels(t *testing.T) {
	created := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v2/upload":
			fmt.Fprint(w, `{"upload_url":"https://uploads.example.invalid/speech.wav"}`)
		case "POST /v2/transcript":
			fmt.Fprint(w, `{"id":"job","status":"queued"}`)
			w.(http.Flusher).Flush()
			close(created)
		default:
			t.Errorf("unexpected polling before interval elapsed")
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	engine := NewAssemblyAI(testSecrets{secretID: secretKey}, WithHTTPClient(server.Client()), WithAssemblyAIPollInterval(time.Hour))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := engine.Transcribe(ctx, testAudio(), testOptions(server.URL))
		result <- err
	}()
	select {
	case <-created:
		cancel()
	case err := <-result:
		t.Fatalf("returned before creating job: %v", err)
	case <-ctx.Done():
		t.Fatal("job was not created")
	}
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Errorf("canceled queued transcription = %v", err)
	}
}

type testAliyunBody struct {
	Model string `json:"model"`
	Input struct {
		Messages []dashScopeMessage `json:"messages"`
	} `json:"input"`
	Parameters struct {
		ASROptions struct {
			Language  string `json:"language"`
			EnableITN bool   `json:"enable_itn"`
		} `json:"asr_options"`
	} `json:"parameters"`
}

func TestAliyunTranscriptionAndProbe(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assertRoute(t, r, "POST", "/api/v1/services/aigc/multimodal-generation/generation")
		assertField(t, "authorization", r.Header.Get("Authorization"), "Bearer "+secretKey)
		body := readJSON[testAliyunBody](t, r.Body)
		messages := body.Input.Messages
		if len(messages) == 0 {
			t.Error("missing input messages")
			http.Error(w, "missing messages", http.StatusBadRequest)
			return
		}
		user := messages[len(messages)-1]
		assertField(t, "audio message role", user.Role, "user")
		if len(user.Content) != 1 {
			t.Error("missing audio content")
			http.Error(w, "missing audio", http.StatusBadRequest)
			return
		}
		prefix, encoded, _ := strings.Cut(user.Content[0].Audio, ",")
		assertField(t, "data URI MIME", prefix, "data:audio/wav;base64")
		wav, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Error(err)
		}
		checkWAVHeader(t, wav)
		if bytes.Equal(wav, newWAV(wavRate)) {
			assertField(t, "probe model", body.Model, "qwen3-asr-flash")
			assertField(t, "probe auto-language", body.Parameters.ASROptions.Language, "")
			if len(messages) != 1 {
				t.Error("probe should contain only generated audio")
			}
			fmt.Fprint(w, `{"output":{"choices":[{"message":{"content":[{"text":""}]}}]}}`)
			return
		}
		assertField(t, "configured model", body.Model, "qwen3-asr-flash-test")
		assertField(t, "language", body.Parameters.ASROptions.Language, "en")
		if len(messages) != 2 || len(messages[0].Content) != 1 {
			t.Error("missing glossary")
		} else {
			assertField(t, "glossary role", messages[0].Role, "system")
			assertField(t, "glossary", messages[0].Content[0].Text, "Glossary: Mypeless, Go Tools")
		}
		fmt.Fprint(w, `{"output":{"choices":[{"message":{"content":[{"text":"Hello Mypeless"}],"annotations":[{"language":"en"}]}}]}}`)
	}))
	defer server.Close()

	engine := NewAliyun(testSecrets{secretID: secretKey}, WithHTTPClient(server.Client()))
	opts := testOptions(server.URL + "/api/v1")
	opts.Config.Model = "qwen3-asr-flash-test"
	checkTranscript(t, engine, opts, "en")
	opts.Config.Model, opts.Config.Language = "", ""
	if err := engine.TestConnection(t.Context(), opts.Config); err != nil {
		t.Fatal(err)
	}

	for region, want := range map[string]string{
		"":               "https://dashscope.aliyuncs.com",
		"cn-beijing":     "https://dashscope.aliyuncs.com",
		"ap-southeast-1": "https://dashscope-intl.aliyuncs.com",
		"international":  "https://dashscope-intl.aliyuncs.com",
	} {
		if got := aliyunBase(region); got != want {
			t.Errorf("%q region base = %q, want %q", region, got, want)
		}
	}
}

type testVolcBody struct {
	User struct {
		UID string `json:"uid"`
	} `json:"user"`
	Audio struct {
		Data     []byte `json:"data"`
		Format   string `json:"format"`
		Language string `json:"language"`
	} `json:"audio"`
	Request struct {
		Model  string `json:"model_name"`
		Corpus struct {
			Context string `json:"context"`
		} `json:"corpus"`
	} `json:"request"`
}

func TestVolcengineTranscriptionAndProbe(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assertRoute(t, r, "POST", "/api/v3/auc/bigmodel/recognize/flash")
		assertField(t, "sequence", r.Header.Get("X-Api-Sequence"), "-1")
		if _, err := uuid.Parse(r.Header.Get("X-Api-Request-Id")); err != nil {
			t.Errorf("invalid request UUID: %v", err)
		}
		body := readJSON[testVolcBody](t, r.Body)
		checkWAVHeader(t, body.Audio.Data)
		assertField(t, "audio format", body.Audio.Format, "wav")
		assertField(t, "model", body.Request.Model, "bigmodel")
		if bytes.Equal(body.Audio.Data, newWAV(wavRate)) {
			assertField(t, "API key", r.Header.Get("X-Api-Key"), secretKey)
			assertField(t, "default resource ID", r.Header.Get("X-Api-Resource-Id"), "volc.bigasr.auc_turbo")
			assertField(t, "probe language", body.Audio.Language, "")
			w.Header().Set("X-Api-Status-Code", "20000003")
			return
		}
		assertField(t, "app ID", r.Header.Get("X-Api-App-Key"), "123")
		assertField(t, "access token", r.Header.Get("X-Api-Access-Key"), secretKey)
		assertField(t, "UID", body.User.UID, "123")
		assertField(t, "custom resource ID", r.Header.Get("X-Api-Resource-Id"), "custom-recording-resource")
		assertField(t, "language", body.Audio.Language, "en-US")
		var dictionary struct {
			Hotwords []struct{ Word string } `json:"hotwords"`
		}
		if err := json.Unmarshal([]byte(body.Request.Corpus.Context), &dictionary); err != nil {
			t.Error(err)
		}
		var terms []string
		for _, entry := range dictionary.Hotwords {
			terms = append(terms, entry.Word)
		}
		if !slices.Equal(terms, []string{"Mypeless", "Go Tools"}) {
			t.Errorf("hotwords = %v", terms)
		}
		w.Header().Set("X-Api-Status-Code", "20000000")
		fmt.Fprint(w, `{"result":{"text":"Hello Mypeless","language":"en-US"}}`)
	}))
	defer server.Close()

	opts := testOptions(server.URL + "/api/v3/auc/bigmodel")
	opts.Config.Language = "en"
	opts.Config.ResourceID = "custom-recording-resource"
	for _, credential := range []string{"123:" + secretKey, fmt.Sprintf(`{"appId":"123","accessToken":%q}`, secretKey)} {
		engine := NewVolcengine(testSecrets{secretID: credential}, WithHTTPClient(server.Client()))
		checkTranscript(t, engine, opts, "en-US")
	}
	opts.Config.ResourceID, opts.Config.Language = "", ""
	engine := NewVolcengine(testSecrets{secretID: secretKey}, WithHTTPClient(server.Client()))
	if err := engine.TestConnection(t.Context(), opts.Config); err != nil {
		t.Fatal(err)
	}

	for _, credential := range []string{"123:", ":access-token", `{"appId":"123"}`, "{bad-json"} {
		bad := NewVolcengine(testSecrets{secretID: credential}, WithHTTPClient(server.Client()))
		err := bad.TestConnection(t.Context(), opts.Config)
		if !errors.Is(err, domain.ErrInvalidConfig) || strings.Contains(err.Error(), credential) {
			t.Errorf("invalid credential error = %v", err)
		}
	}
}

func TestProviderErrorsInSuccessfulHTTPResponsesAreRedacted(t *testing.T) {
	for _, id := range []domain.STTProvider{domain.STTAliyun, domain.STTVolcengine, domain.STTAssemblyAI} {
		t.Run(string(id), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch id {
				case domain.STTAliyun:
					fmt.Fprintf(w, `{"code":%q,"message":%q}`, secretKey, secretKey)
				case domain.STTVolcengine:
					w.Header().Set("X-Api-Status-Code", secretKey)
					w.Header().Set("X-Api-Message", secretKey)
				case domain.STTAssemblyAI:
					if r.URL.Path == "/v2/upload" {
						fmt.Fprint(w, `{"upload_url":"https://uploads.example.invalid/speech.wav"}`)
					} else {
						fmt.Fprintf(w, `{"status":"error","error":%q}`, secretKey)
					}
				}
			}))
			defer server.Close()
			engine := cloudProvider(t, id, secretKey, WithHTTPClient(server.Client()))
			if _, err := engine.Transcribe(t.Context(), testAudio(), testOptions(server.URL)); err == nil || strings.Contains(err.Error(), secretKey) {
				t.Errorf("unsafe or missing provider error = %v", err)
			}
		})
	}
}

func TestOpenAIProbeWithoutModelsRoute(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/models":
			http.NotFound(w, r)
		case "POST /v1/audio/transcriptions":
			assertField(t, "probe model", r.FormValue("model"), "whisper-1")
			file, _, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				http.Error(w, "missing audio", http.StatusBadRequest)
				return
			}
			defer file.Close()
			defer r.MultipartForm.RemoveAll()
			if !bytes.Equal(readBody(t, file), newWAV(wavRate)) {
				t.Error("probe should send generated silence")
			}
			fmt.Fprint(w, `{"text":""}`)
		default:
			t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	engine := NewOpenAI(nil, WithHTTPClient(server.Client()))
	if err := engine.TestConnection(t.Context(), domain.STTConfig{BaseURL: server.URL + "/v1"}); err != nil {
		t.Fatal(err)
	}
}
