package screen

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestAnnexB(t *testing.T) {
	for _, test := range []struct {
		codec      domain.ScreenCodec
		params     [][]byte
		key, delta []byte
	}{
		{domain.ScreenCodecH264, [][]byte{{0x67, 1}, {0x68, 2}}, []byte{0x65, 3}, []byte{0x41, 4}},
		{domain.ScreenCodecHEVC, [][]byte{{64, 1}, {66, 1}, {68, 1}}, []byte{38, 1}, []byte{0, 1}},
	} {
		var input, want []byte
		for _, nal := range test.params {
			want = append(want, 0, 0, 0, 1)
			want = append(want, nal...)
		}
		for _, nal := range [][]byte{test.key, test.delta} {
			input = binary.BigEndian.AppendUint32(input, uint32(len(nal)))
			input = append(input, nal...)
			want = append(want, 0, 0, 0, 1)
			want = append(want, nal...)
		}
		sample, err := annexB(test.codec, input, test.params)
		if err != nil || !sample.Keyframe || !bytes.Equal(sample.Data, want) {
			t.Fatal(sample, err)
		}
		delta, err := annexB(test.codec, input[6:], nil)
		if err != nil || delta.Keyframe || !bytes.Equal(delta.Data, want[len(want)-6:]) {
			t.Fatal(delta, err)
		}
		for _, params := range [][][]byte{nil, {{1}, {2}, {3}}} {
			if _, err := annexB(test.codec, input, params); err == nil {
				t.Fatal(params)
			}
		}
		for _, data := range [][]byte{nil, {0}, {0, 0, 0, 0}, {0, 0, 0, 2, 1}, {0, 0, 0, 1, 128}, {0, 0, 0, 2, 0, 0}} {
			if _, err := annexB(test.codec, data, nil); err == nil {
				t.Fatal(data)
			}
		}
	}
}
