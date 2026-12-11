# Mypeless

Mypeless is a local-first macOS voice input and AI assistant in Go, with native
UI drawn by MyGo. It follows OpenTypeless's local-first workflow. The initial
scaffold opens a native window and defines the contracts for recording,
dictation, AI editing, Ask, and local data management.

The target platform is macOS 13 or later. Apple Speech is the default
transcriber in the shared settings and requires on-device recognition.
The design supports user-configured speech and OpenAI-compatible AI providers,
with credentials stored in the macOS Keychain.

## Build and test

Use Go 1.27.3. On macOS, run the commands below from the repository root.

```sh
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 go tool mygo build
```

The packaging command produces an ad-hoc-signed app and disk image under
`build/`. Read [AGENTS.md](AGENTS.md) for module ownership and UI testing
guidance.

The UI catalogs adapt English and Simplified Chinese text from OpenTypeless.
See [LICENSE](LICENSE) for the MIT license and attribution.
