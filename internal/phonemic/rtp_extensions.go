package phonemic

import "github.com/pion/rtp"

const (
	transportCCURI  = "http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01"
	playoutDelayURI = "http://www.webrtc.org/experiments/rtp-hdrext/playout-delay"
)

// marshalPlayoutDelayZero encodes RFC 8834 playout-delay with min=max=0.
func marshalPlayoutDelayZero() []byte {
	return []byte{0, 0, 0}
}

func injectPlayoutDelayZero(packet *rtp.Packet, extensionID uint8) error {
	if packet == nil || extensionID == 0 {
		return nil
	}
	return packet.Header.SetExtension(extensionID, marshalPlayoutDelayZero())
}
