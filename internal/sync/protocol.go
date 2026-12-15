package sync

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/ybbapp/mypeless/internal/profile/syncpath"
	"github.com/ybbapp/mypeless/internal/storage"
)

const maxBytes = 8 << 20
const maxSealedProfileBytes = 8*syncpath.MaxBytes + 4096
const vaultDir = "v1/vaults/"
const cryptoDir = "v1/crypto/"

var filename = regexp.MustCompile(`^v1/devices/([0-9a-f-]{36})/([1-9][0-9]*)-([1-9][0-9]*)-([0-9a-f]{64})\.json\.gz$`)

type Block struct {
	Version       int
	Vault, Writer string
	Seq           int64
	Event         storage.Event
}
type envelope struct {
	Block  Block
	SHA256 string
}

func validID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id && parsed.Version() == 4 && parsed.Variant() == uuid.RFC4122
}
func digest(block Block) (string, error) {
	data, err := json.Marshal(block)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}
func (block Block) path(hash string) string {
	return fmt.Sprintf("v1/devices/%s/%d-%d-%s.json.gz", block.Writer, block.Seq, block.Seq, hash)
}

func encode(block Block) (string, []byte, error) {
	if !storage.ValidCounter(block.Event.Counter) {
		return "", nil, ErrInvalid
	}
	hash, err := digest(block)
	if err != nil {
		return "", nil, err
	}
	raw, err := json.Marshal(envelope{block, hash})
	if err != nil || len(raw) > maxBytes {
		return "", nil, ErrInvalid
	}
	var buf bytes.Buffer
	writer := gzip.NewWriter(&buf)
	if _, err = writer.Write(raw); err != nil {
		return "", nil, err
	}
	if err = writer.Close(); err != nil {
		return "", nil, err
	}
	return hash, buf.Bytes(), nil
}

func decode(path, vault string, data []byte) (envelope, error) {
	var packet envelope
	if len(data) > maxBytes {
		return packet, ErrInvalid
	}
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return packet, ErrInvalid
	}
	defer reader.Close()
	raw, err := limited(reader)
	if err != nil {
		return packet, ErrInvalid
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if !json.Valid(raw) || decoder.Decode(&packet) != nil {
		return packet, ErrInvalid
	}
	block := packet.Block
	event := block.Event
	hash, err := digest(block)
	if err != nil || hash != packet.SHA256 || block.path(hash) != path || block.Version != 1 || vault != "" && block.Vault != vault || !validID(block.Vault) || !validID(block.Writer) || block.Seq < 1 || !validID(event.Device) || !storage.ValidCounter(event.Counter) || event.Key == "" {
		return packet, ErrInvalid
	}
	if strings.HasPrefix(event.Kind, "profile_") {
		if event.Kind != "profile_sealed" || event.Key != "markdown" || !validID(event.KeyID) || len(event.Data) == 0 || len(event.Data) > maxSealedProfileBytes {
			return packet, ErrInvalid
		}
	}
	if strings.HasPrefix(event.Kind, "secret_") {
		var ciphertext []byte
		if !validID(event.KeyID) || !storage.CredentialName.MatchString(event.Key) || event.Baseline || json.Unmarshal(event.Data, &ciphertext) != nil || len(ciphertext) < 28 {
			return packet, ErrInvalid
		}
	}
	if event.Kind == "history_clear_all" {
		if event.Baseline || !validID(event.Key) || event.Epoch != event.Stamp()+":"+event.Key {
			return packet, ErrInvalid
		}
	} else if event.Epoch != "" {
		parts := strings.Split(event.Epoch, ":")
		if !strings.HasPrefix(event.Kind, "history_") || len(parts) != 4 || parts[0] != "1" || len(parts[1]) != 19 || !validID(parts[2]) || !validID(parts[3]) {
			return packet, ErrInvalid
		}
		counter, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || counter < 1 || counter >= event.Counter {
			return packet, ErrInvalid
		}
	}
	return packet, nil
}
