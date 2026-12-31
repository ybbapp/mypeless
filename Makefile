.DEFAULT_GOAL := help

GO_ENV := CGO_ENABLED=0
ARCH := $(shell go env GOHOSTARCH)
MACOS_APP := build/darwin-$(ARCH)/Mypeless.app

IOS_FLAGS :=
ifdef DEVICE
IOS_FLAGS += --device "$(DEVICE)"
endif
ifeq ($(NO_LAUNCH),1)
IOS_FLAGS += --no-launch
endif
ifdef IPA
IOS_FLAGS += --ipa "$(IPA)"
endif

.PHONY: help check test vet build web-test check-all \
        macos macos-release macos-install macos-beta macos-install-beta \
        ios-devices ios-build ios-install ios-build-beta ios-install-beta \
        android android-beta android-install windows \
        web-version-sync web-deploy web-deploy-beta release

help: ## Show available targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  %-18s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

check: test vet build ## Run Go test, vet, and build (CGO_ENABLED=0)

test: ## Run Go unit tests
	$(GO_ENV) go test ./...

vet: ## Run Go vet
	$(GO_ENV) go vet ./...

build: ## Compile Go packages
	$(GO_ENV) go build ./...

web-test: ## Run web/stream tests
	cd web/stream && npm test

check-all: check web-test ## Run all Go and web/stream checks

macos: ## Build and sign macOS .app, .zip, and update archive (set BUILD_DMG=1 for .dmg)
	./scripts/package-macos.sh

macos-beta: ## Build and sign Mypeless Beta
	CHANNEL=beta ./scripts/package-macos.sh

macos-install-beta: macos-beta ## Install the signed Beta app
	rm -rf "/Applications/Mypeless Beta.app"
	ditto "build/darwin-$(ARCH)-beta/Mypeless Beta.app" "/Applications/Mypeless Beta.app"

macos-release: ## Build, Developer ID sign, and notarize macOS .app and .zip (set BUILD_DMG=1 for .dmg)
	BUILD_MODE=release RELEASE_SIGN=1 NOTARIZE=1 ./scripts/package-macos.sh

macos-install: macos ## Build, sign, and install /Applications/Mypeless.app
	rm -rf /Applications/Mypeless.app
	ditto "$(MACOS_APP)" /Applications/Mypeless.app

ios-devices: ## List connected iOS test devices
	go tool mygo devices

ios-build: ## Build signed iOS .ipa only (run on elm; optional DEVICE=...)
	./scripts/install-ios.sh --build-only $(IOS_FLAGS)

ios-install: ## Install iOS .ipa to connected device (optional IPA=<path> DEVICE=... NO_LAUNCH=1)
	./scripts/install-ios.sh $(IOS_FLAGS)

ios-build-beta: ## Build signed iOS Beta .ipa only (optional DEVICE=...)
	CHANNEL=beta ./scripts/install-ios.sh --build-only $(IOS_FLAGS)

ios-install-beta: ## Install iOS Beta .ipa (optional IPA=<path> DEVICE=... NO_LAUNCH=1)
	CHANNEL=beta ./scripts/install-ios.sh $(IOS_FLAGS)

android: ## Build Android APK (optional ANDROID_PLATFORM=android/arm64)
	./scripts/build-android.sh

android-beta: ## Build Android Beta APK (optional ANDROID_PLATFORM=android/arm64)
	CHANNEL=beta ./scripts/build-android.sh

android-install: ## Build and install Android APK via adb
	./scripts/build-android.sh --install

windows: ## Build Windows executable and installer
	./scripts/build-windows.sh

web-version-sync: ## Sync web/stream version from mygo.json and today's build date
	node scripts/sync-web-version.mjs

web-deploy: web-version-sync ## Deploy web/stream to Cloudflare Workers
	cd web/stream && npx wrangler deploy

web-deploy-beta: web-version-sync ## Deploy the Beta Worker
	cd web/stream && npx wrangler deploy --env beta

release: ## Build and publish GitHub Release (macOS + Windows + optional Android)
	BUILD_MODE=release ./scripts/release-macos-github.sh

.PHONY: ime-fetch ime-build ime-check ime-build-seed ime-check-seed ime-build-all ime-publish-packs
IME_DIST_DEFAULT := $(HOME)/Library/Caches/mypeless/ime/v2
IME_SEED_DIST_DEFAULT := $(if $(IME_DIST),$(IME_DIST),$(IME_DIST_DEFAULT))/seed
IME_FLAGS = $(if $(IME_SOURCE),--source="$(IME_SOURCE)") \
	$(if $(filter 1 true,$(IME_NO_ASSOC)),--no-assoc) \
	$(if $(filter 1 true,$(IME_NO_LM)),--no-lm) \
	$(if $(IME_WANXIANG_GRAM),--wanxiang-gram "$(IME_WANXIANG_GRAM)") \
	$(if $(filter 1 true,$(IME_NO_WANXIANG_GRAM)),--no-wanxiang-gram) \
	$(if $(IME_DOMAIN_URL),--domain-url "$(IME_DOMAIN_URL)") \
	$(if $(IME_INPUT),--input "$(IME_INPUT)") $(if $(IME_DIST),--out "$(IME_DIST)")
IME_SEED_FLAGS = $(if $(IME_SOURCE),--source="$(IME_SOURCE)") \
	$(if $(filter 1 true,$(IME_NO_ASSOC)),--no-assoc) $(if $(IME_DOMAIN_URL),--domain-url "$(IME_DOMAIN_URL)") \
	$(if $(IME_INPUT),--input "$(IME_INPUT)") --profile=seed --out "$(or $(IME_SEED_DIST),$(IME_SEED_DIST_DEFAULT))"
IME_PUBLISH_FLAGS = $(if $(IME_FULL_DIST),--dist "$(IME_FULL_DIST)",$(if $(IME_DIST),--dist "$(IME_DIST)")) \
	$(if $(IME_RELEASE_REPO),--repo "$(IME_RELEASE_REPO)") \
	$(if $(IME_PACKS_TAG),--tag "$(IME_PACKS_TAG)") \
	$(if $(filter 1 true,$(DRY_RUN)),--dry-run) \
	$(if $(filter 1 true,$(SKIP_LATEST_BRIDGE)),--skip-latest-bridge)
ime-fetch: ## Cache and verify the locked IME sources
	$(GO_ENV) go run ./cmd/ime-dict-build --fetch $(IME_FLAGS)

ime-build: ## Generate bilingual MPY1, MPA1 and desktop readings (optional IME_INPUT and IME_DIST)
	$(GO_ENV) go run ./cmd/ime-dict-build $(IME_FLAGS)

ime-check: ## Build twice, compare bytes and check dictionary lookups
	$(GO_ENV) go run ./cmd/ime-dict-build --check $(IME_FLAGS)

ime-build-seed: ## Generate lightweight offline seed packs (<= 3.0 MiB, optional IME_SEED_DIST)
	$(GO_ENV) go run ./cmd/ime-dict-build $(IME_SEED_FLAGS)

ime-check-seed: ## Build seed packs twice, compare bytes and check coverage and size budgets
	$(GO_ENV) go run ./cmd/ime-dict-build --check $(IME_SEED_FLAGS)

ime-build-all: ime-build ime-build-seed ## Generate both full and seed IME packs with manifests

ime-publish-packs: ## Publish IME lexicon packs without releasing app binaries (optional IME_DIST, DRY_RUN=1)
	./scripts/publish-ime-packs.sh $(IME_PUBLISH_FLAGS)
