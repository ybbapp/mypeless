//go:build !darwin

package phonemic

func registerBonjour(string, int) func() { return func() {} }
