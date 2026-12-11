package domain

import "context"

type TranscribeOptions struct {
	Config     STTConfig
	Vocabulary []DictionaryEntry
}

type Transcription struct {
	Text     string
	Language string
}

// STTEngine resolves Config.CredentialKey through its injected SecretStore.
type STTEngine interface {
	ID() STTProvider
	Name() string
	RequiresAPIKey() bool         // describes the default endpoint
	SupportedLanguages() []string // BCP 47 tags; empty means no fixed list
	Transcribe(ctx context.Context, audio AudioBuffer, opts TranscribeOptions) (Transcription, error)
	TestConnection(ctx context.Context, config STTConfig) error
}

type STTRegistry interface {
	Engine(provider STTProvider) (STTEngine, error) // ErrNotFound for unregistered IDs
	Engines() []STTEngine
}

type PolishRequest struct {
	Text         string
	Language     string
	Scene        Scene
	App          ActiveAppContext
	Instructions string
	Vocabulary   []DictionaryEntry
}

type TranslateRequest struct {
	Text           string
	SourceLanguage string
	TargetLanguage string
}

type CompletionRequest struct {
	Instructions string
	Messages     []AskMessage
}

type AskRequest struct {
	Target   ActiveAppContext // selected text is contextual data from the captured target
	Messages []AskMessage     // ordered turns including the latest question
}

// LLMClient resolves config.CredentialKey through its injected SecretStore.
// StreamAsk invokes onDelta serially with appended text. It returns nil when
// the answer is complete and stops on context cancellation or callback error.
type LLMClient interface {
	Polish(ctx context.Context, config LLMConfig, request PolishRequest) (string, error)
	Translate(ctx context.Context, config LLMConfig, request TranslateRequest) (string, error)
	Complete(ctx context.Context, config LLMConfig, request CompletionRequest) (string, error)
	StreamAsk(ctx context.Context, config LLMConfig, request AskRequest, onDelta func(string) error) error
	TestConnection(ctx context.Context, config LLMConfig) error
	ListModels(ctx context.Context, config LLMConfig) ([]string, error)
}

// SecretStore keeps credential values out of Settings, history and UI snapshots.
// Get returns ErrNotFound for a missing key. Delete is safe to repeat.
type SecretStore interface {
	Get(ctx context.Context, key string) ([]byte, error)
	Set(ctx context.Context, key string, value []byte) error
	Delete(ctx context.Context, key string) error
}
