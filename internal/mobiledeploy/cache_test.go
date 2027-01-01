package mobiledeploy

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestCacheReverify(t *testing.T) {
	file := filepath.Join(t.TempDir(), "cached.ipa")
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("original")))
	for _, s := range []string{"original", "modified", "truncated"} {
		if e := os.WriteFile(file, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
		if verified(file, 8, hash, nil) != (s == "original") {
			t.Fatal(s)
		}
	}
}
