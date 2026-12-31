package domain

import "errors"

// MaxUserDictionaries is the maximum number of active user-imported external dictionaries.
const MaxUserDictionaries = 4

// ErrUserDictionaryLimitReached indicates the maximum number of external user
// dictionaries is already installed.
var ErrUserDictionaryLimitReached = errors.New("maximum user dictionaries reached")

// UserDictionaryInfo describes an installed user-imported external dictionary pack.
type UserDictionaryInfo struct {
	ID           string
	Name         string
	SourceFormat string // "scel", "rime", "txt"
	Words        int
	Bytes        int64
	SHA256       string
	CreatedAt    int64
	Skipped      int
	Truncated    int
}

// UserDictionaryManager manages user-imported external dictionaries (.scel/.dict.yaml/.txt).
type UserDictionaryManager interface {
	ListUserDictionaries() []UserDictionaryInfo
	ImportUserDictionary(path string) (UserDictionaryInfo, error)
	DeleteUserDictionary(id string) error
}
