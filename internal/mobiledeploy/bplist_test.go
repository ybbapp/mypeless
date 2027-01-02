package mobiledeploy

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"reflect"
	"testing"
	"time"
)

const binaryPlistFixture = "YnBsaXN0MDDUAQIDBAUGBxFVQVNDSUlYRXh0ZW5kZWRWTmVzdGVkV1VuaWNvZGVVaGVsbG9fEBB4eHh4eHh4eHh4eHh4eHh40QgJVWl0ZW1zpwoLDA0ODxAJCBD/E//////////WI0AMAAAAAAAAM0HIdFBSgAAARHRlc3RlT2BZfQAg2DzfuQgRFyAnLzVIS1FZWltdZm94fQAAAAAAAAEBAAAAAAAAABIAAAAAAAAAAAAAAAAAAACI"

func TestBinaryPlist(t *testing.T) {
	data, err := base64.StdEncoding.DecodeString(binaryPlistFixture)
	if err != nil {
		t.Fatal(err)
	}
	want := dict{"ASCII": "hello", "Extended": "xxxxxxxxxxxxxxxx", "Unicode": "你好 🎹", "Nested": dict{"items": []any{true, false, int64(255), int64(-42), 3.5, time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC), []byte("test")}}}
	got, err := plist(data)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded %#v, %v", got, err)
	}
	roundtrip, err := plist(encodePlist(got))
	if err != nil || !reflect.DeepEqual(roundtrip, want) {
		t.Fatalf("round trip %#v, %v", roundtrip, err)
	}
	for _, test := range []struct {
		name   string
		mutate func([]byte) []byte
	}{
		{"truncated", func(b []byte) []byte { return b[:len(b)-1] }},
		{"bad header", func(b []byte) []byte { b[7] = '1'; return b }},
		{"cycle", func(b []byte) []byte { b[13] = 0; return b }},
		{"out of bounds ref", func(b []byte) []byte { b[13] = 255; return b }},
		{"invalid surrogate", func(b []byte) []byte { b[134] = 0; return b }},
		{"duplicate key", func(b []byte) []byte { b[10] = b[9]; return b }},
		{"duplicate offsets", func(b []byte) []byte { b[137] = b[136]; return b }},
		{"integer overflow", func(b []byte) []byte { binary.BigEndian.PutUint64(b[len(b)-24:], ^uint64(0)); return b }},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := plist(test.mutate(bytes.Clone(data))); err == nil {
				t.Fatal("accepted malformed plist")
			}
		})
	}
}

func FuzzBinaryPlist(f *testing.F) {
	seed, _ := base64.StdEncoding.DecodeString(binaryPlistFixture)
	f.Add(seed)
	f.Fuzz(func(t *testing.T, data []byte) { _, _ = binaryPlist(data) })
}
