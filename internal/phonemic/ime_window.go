package phonemic

import (
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/ybbapp/mypeless/internal/imepack"
	"github.com/ybbapp/mypeless/internal/imepack/personal"
	"github.com/ybbapp/mypeless/internal/stt"
)

// EnableIME enables automatic personal pinyin dictionary sharing for paired controller devices.
func (service *Service) EnableIME(dir string, export func() stt.VocabularySnapshot) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	resources := filepath.Dir(exe)
	if runtime.GOOS == "darwin" {
		resources = filepath.Join(resources, "..", "Resources")
	}
	compiler := &personal.Compiler{Dir: dir, Table: filepath.Join(resources, "ime", "readings.tsv"), Export: export}
	catalog := domainCatalog(filepath.Join(resources, "ime", "domains-manifest.json"))
	compiler.Recommend = func(s stt.VocabularySnapshot) []imepack.Recommendation {
		return recommendedPacks(s, catalog, time.Now())
	}
	service.mu.Lock()
	service.ime = &imeProvider{snapshot: compiler.Snapshot}
	service.mu.Unlock()
}
