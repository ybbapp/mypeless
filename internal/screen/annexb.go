package screen

import (
	"encoding/binary"
	"errors"

	"github.com/ybbapp/mypeless/internal/domain"
)

var invalidNAL = errors.New("screen: invalid video access unit")

func nalType(codec domain.ScreenCodec, data []byte) int {
	if len(data) == 0 || data[0]&128 != 0 {
		return -1
	}
	if codec == domain.ScreenCodecHEVC {
		if len(data) < 2 || data[1]&7 == 0 {
			return -1
		}
		return int(data[0] >> 1 & 63)
	}
	return int(data[0] & 31)
}

func annexB(codec domain.ScreenCodec, data []byte, parameters [][]byte) (domain.ScreenSample, error) {
	var sample domain.ScreenSample
	if len(data) == 0 {
		return sample, invalidNAL
	}
	appendNAL := func(nal []byte) {
		sample.Data = append(sample.Data, 0, 0, 0, 1)
		sample.Data = append(sample.Data, nal...)
	}
	for len(data) > 0 {
		if len(data) < 4 {
			return domain.ScreenSample{}, invalidNAL
		}
		size := int(binary.BigEndian.Uint32(data))
		data = data[4:]
		if size > len(data) {
			return domain.ScreenSample{}, invalidNAL
		}
		kind := nalType(codec, data[:size])
		if kind <= 0 && !(kind == 0 && codec == domain.ScreenCodecHEVC) {
			return domain.ScreenSample{}, invalidNAL
		}
		if codec == domain.ScreenCodecHEVC && kind >= 16 && kind <= 21 || codec == domain.ScreenCodecH264 && kind == 5 {
			sample.Keyframe = true
		}
		appendNAL(data[:size])
		data = data[size:]
	}
	if sample.Keyframe {
		first, count := 7, 2
		if codec == domain.ScreenCodecHEVC {
			first, count = 32, 3
		}
		if len(parameters) < count {
			return domain.ScreenSample{}, invalidNAL
		}
		body := sample.Data
		sample.Data = nil
		for index, nal := range parameters[:count] {
			if nalType(codec, nal) != first+index {
				return domain.ScreenSample{}, invalidNAL
			}
			appendNAL(nal)
		}
		sample.Data = append(sample.Data, body...)
	}
	return sample, nil
}
