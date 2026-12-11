# Mypeless contributor guide

Mypeless is a local-first macOS voice input and AI assistant. Build desktop
code with `CGO_ENABLED=0` and use `github.com/egoist/mygo/ui` for all windows.
Native platform calls go through `purego`; keep cgo, WebViews, and JavaScript
runtime dependencies out of the app. Use `modernc.org/sqlite` for SQLite.
The user chooses any remote provider and supplies their own credentials.
Keep API keys in the system Keychain via `domain.SecretStore`.

## Wave 2 directory ownership

| Unit | Exclusive directories | Responsibility |
| --- | --- | --- |
| u1 macOS native | `internal/audio/`, `internal/hotkey/`, `internal/native/` | Capture, global shortcuts, focus, selection, injection, clipboard, and permissions |
| u2 STT engines | `internal/stt/` | Apple Speech, compatible/cloud speech providers, registry, and WAV encoding |
| u3 LLM and pipeline | `internal/llm/`, `internal/storage/`, `internal/pipeline/`, `internal/scenes/`, `internal/dictionary/` | AI requests, SQLite, scene resolution, corrections, and controller |
| u4 main UI | `internal/ui/` except `internal/ui/overlay/` | Main window, onboarding, permission flow, and tray |
| u5 overlays | `internal/ui/overlay/` | Capsule and Ask panel |

Wave 1 owns `internal/domain/`, `internal/i18n/`, and the root scaffold.
Coordinate changes to these shared files and the recorded dependency versions
before committing them. Wave 3 wires the concrete adapters together in
`main.go`. Keep implementation imports out of `internal/domain/`.
UI packages receive a `domain.Controller` through constructors. Build native
windows with `mygo.WindowOptions.Content: ui.View(...)`.

## Working with the contracts

- The controller owns application state. Views render `domain.AppSnapshot` and
  subscribe with a context tied to their lifecycle. Reopen list queries when
  `LibraryRevision` changes. A subscriber may skip intermediate revisions.
- Capture the target before showing Ask. When acting on an answer, use the
  captured target and validate the session and message IDs. Report a changed
  target so the UI can offer copying, and keep selected text out of history.
- A microphone recorder returns its complete audio from `Stop`. The optional
  preview streams can drop data. Copy their levels into a bounded window
  before publishing a new snapshot.
- Adapt the real MyGo signatures at the boundary. `mygo.Secrets` methods
  accept no context, and `mygo.ErrSecretNotFound` maps to
  `domain.ErrNotFound`. MyGo's `permissionflow` covers microphone,
  accessibility, and input monitoring. Apple Speech authorization uses
  the Speech framework.
- Add visible text to both flat JSON catalogs in `internal/i18n/locales/`.
  Use dot-separated keys and explicit positional arguments like `%[1]v`.
  Return localization keys and safe formatting arguments for status updates.

## Tests and build

Use a small fake controller and `ui.NewTester(func(), width, height)` for UI
tests. Click by accessible label, drive input with the tester, and assert the
resulting command or state. Use `Advance` for animation time. Keep native
permission prompts, hotkeys, clipboard access, and HTTP out of headless tests.
Use screenshots to inspect the native views. Keep `ui.Tester` tests focused on
behavior, with explicit checks for any asynchronous state delivery.

```sh
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 go tool mygo build
```

MyGo reads `mygo.json` directly. The packaging command creates local macOS
artifacts under `build/` and uses MyGo's default ad-hoc signing.
