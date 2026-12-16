//go:build !darwin

package native

// PreferredLanguages is unavailable off macOS. Callers fall back to
// locale environment variables.
func PreferredLanguages() []string { return nil }
