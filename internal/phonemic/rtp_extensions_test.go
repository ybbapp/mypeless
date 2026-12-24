package phonemic

import (
	"github.com/pion/rtp"
	"testing"
)

func TestPlayoutDelayZeroEncodingAndInjection(t *testing.T) {
	p := &rtp.Packet{}
	if err := injectPlayoutDelayZero(p, 4); err != nil {
		t.Fatal(err)
	}
	value := p.Header.GetExtension(4)
	if len(value) != 3 || value[0] != 0 || value[1] != 0 || value[2] != 0 {
		t.Fatalf("%v", value)
	}
}
