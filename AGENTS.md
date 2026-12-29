# Mypeless contributor guide

Mypeless is a local-first macOS voice input and AI assistant. Build desktop
code with `CGO_ENABLED=0` and use `github.com/egoist/mygo/ui` for all windows.
Native platform calls go through `purego`; keep cgo, WebViews, and JavaScript
runtime dependencies out of the app. Use `modernc.org/sqlite` for SQLite.
The user chooses any remote provider and supplies their own credentials.
Keep API keys in the system Keychain via `domain.SecretStore`.

For Codex voice editing, follow the [Agent roadmap and engineering invariants](docs/codex-agent-roadmap.md).

## Wave 2 directory ownership

| Unit | Exclusive directories | Responsibility |
| --- | --- | --- |
| u1 macOS native | `internal/audio/`, `internal/hotkey/`, `internal/native/` | Capture, global shortcuts, focus, selection, injection, clipboard, and permissions |
| u2 STT engines | `internal/stt/` | Apple Speech, compatible/cloud speech providers, registry, and WAV encoding |
| u3 LLM and pipeline | `internal/llm/`, `internal/storage/`, `internal/pipeline/`, `internal/scenes/` | AI requests, SQLite, scene resolution, and controller |
| u4 main UI | `internal/ui/` except `internal/ui/overlay/` | Main window, onboarding, permission flow, and tray |
| u5 overlays | `internal/ui/overlay/` | Capsule |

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
./scripts/package-macos.sh
```

MyGo reads `mygo.json` directly. **Never use ad-hoc signing (bare `go tool mygo build` or `-sign -`) for local macOS packaging or `/Applications/Mypeless.app` installs**—ad-hoc signatures bind macOS TCC permissions and Keychain access to `cdhash` and force re-authorization on every rebuild. Always package with `./scripts/package-macos.sh`, which resolves a valid Keychain codesigning identity from `CODESIGN_IDENTITY`, gitignored `.codesign.local`, `~/.config/mypeless/codesign.env`, or Keychain auto-detection, and refuses ad-hoc builds by default. Never commit personal signing identities to git.

## Release workflow

- Cut and push every release from `main` or a dedicated `release/*` branch—never publish a release tag from a feature branch or an unpushed isolated worktree branch.
- Before releasing from a `release/*` branch, merge every feature intended for that release into it first.
- Every release must have a `v<version>` tag (matching `mygo.json`), and the tagged commit must be on `main` or that `release/*` branch.
- Always push both the release branch (`main` or `release/*`) and the tag together so remote clones can reach every published tag from a branch.
