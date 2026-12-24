package screen

import "github.com/ybbapp/mypeless/internal/domain"

type HEVCProfile uint8

const (
	HEVCMain444 HEVCProfile = iota
	HEVCMain10
	HEVCMain8
	H264Fallback
)

func (p HEVCProfile) String() string {
	switch p {
	case HEVCMain444:
		return "hevc-main444"
	case HEVCMain10:
		return "hevc-main10"
	case HEVCMain8:
		return "hevc-main8"
	default:
		return "h264"
	}
}

func chooseProfile(c domain.ScreenClientStats, macMain444, macMain10 bool) HEVCProfile {
	if c.HEVCMain444 && macMain444 {
		return HEVCMain444
	}
	if c.HEVCMain10 && macMain10 {
		return HEVCMain10
	}
	if c.HEVCMain10 || c.HEVCMain444 {
		return HEVCMain8
	}
	return H264Fallback
}

func nextProfile(p HEVCProfile) HEVCProfile {
	if p >= H264Fallback {
		return H264Fallback
	}
	return p + 1
}
