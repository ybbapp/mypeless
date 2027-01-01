package displayctrl

import (
	"encoding/binary"
	"fmt"
	"strings"
)

// EDID encodes the vendor in big endian and the product in little endian.
func matchesEDID(edid string, vendor, product uint32) bool {
	if vendor == 0 || vendor > 0xffff || product > 0xffff {
		return false
	}
	prefix := fmt.Sprintf("%04X%02X%02X", vendor, byte(product), byte(product>>8))
	return strings.HasPrefix(strings.ToUpper(edid), prefix)
}

func checksum(seed byte, data []byte) byte {
	for _, v := range data {
		seed ^= v
	}
	return seed
}

// IOAV sends the host address (0x51) separately as the data address.
func request(value *uint16) []byte {
	data := []byte{0x82, 1, 0x10}
	if value != nil {
		data = []byte{0x84, 3, 0x10, byte(*value >> 8), byte(*value)}
	}
	return append(data, checksum(0x6e^0x51, data))
}

func decode(data []byte) (uint16, uint16, error) {
	if len(data) != 11 || data[0] != 0x6e || data[1] != 0x88 || data[2] != 2 || data[3] != 0 || data[4] != 0x10 || checksum(0x50, data) != 0 {
		return 0, 0, ErrVerify
	}
	max := binary.BigEndian.Uint16(data[6:])
	v := binary.BigEndian.Uint16(data[8:])
	if max == 0 || v > max {
		return 0, 0, ErrVerify
	}
	return v, max, nil
}
