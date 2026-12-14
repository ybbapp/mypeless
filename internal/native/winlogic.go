package native

import (
	"encoding/binary"
	"errors"
	"math"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/ybbapp/mypeless/internal/domain"
)

type ScreenRect struct {
	X, Y, Width, Height float64
	Primary             bool
}

func winFinite(horizontal, vertical float64) bool {
	return !math.IsNaN(horizontal) && !math.IsNaN(vertical) && !math.IsInf(horizontal, 0) && !math.IsInf(vertical, 0)
}

func winAbsolute(displays []ScreenRect, horizontal, vertical float64) (int32, int32, error) {
	if !winFinite(horizontal, vertical) || len(displays) == 0 {
		return 0, 0, domain.ErrInvalidConfig
	}
	left, top, right, bottom := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	best := math.Inf(1)
	var targetX, targetY float64
	for _, rect := range displays {
		if rect.Width < 1 || rect.Height < 1 {
			return 0, 0, domain.ErrInvalidConfig
		}
		left, top = min(left, rect.X), min(top, rect.Y)
		right, bottom = max(right, rect.X+rect.Width), max(bottom, rect.Y+rect.Height)
		nearX := max(rect.X, min(math.Round(horizontal), rect.X+rect.Width-1))
		nearY := max(rect.Y, min(math.Round(vertical), rect.Y+rect.Height-1))
		if dist := math.Hypot(horizontal-nearX, vertical-nearY); dist < best {
			targetX, targetY, best = nearX, nearY, dist
		}
	}
	normalize := func(pixel, start, end float64) int32 {
		return int32(min(65535, (pixel-start+0.5)*65536/(end-start)))
	}
	return normalize(targetX, left, right), normalize(targetY, top, bottom), nil
}

var winKeys = map[string]uint16{
	"enter": 13, "backspace": 8, "delete": 46, "escape": 27, "tab": 9, "space": 32, " ": 32,
	"up": 38, "down": 40, "left": 37, "right": 39, "home": 36, "end": 35, "pageup": 33, "pagedown": 34,
	"-": 0xbd, "=": 0xbb, "[": 0xdb, "]": 0xdd, "\\": 0xdc, ";": 0xba, "'": 0xde, ",": 0xbc, ".": 0xbe, "/": 0xbf, "`": 0xc0,
}

func winChord(key string, mods []domain.RemoteModifier) ([]uint16, error) {
	const shifted = `!@#$%^&*()_+{}|:"<>?~`
	const plain = "1234567890-=[]\\;',./`"
	shift := false
	if len(key) == 1 {
		if index := strings.IndexByte(shifted, key[0]); index >= 0 {
			key = plain[index : index+1]
			shift = true
		}
	}
	code := winKeys[key]
	if len(key) == 1 && (key[0] >= 'a' && key[0] <= 'z' || key[0] >= 'A' && key[0] <= 'Z' || key[0] >= '0' && key[0] <= '9') {
		code = uint16(strings.ToUpper(key)[0])
	}
	if code == 0 {
		return nil, domain.ErrInvalidConfig
	}
	var keys []uint16
	for _, mod := range mods {
		var vk uint16
		switch mod {
		case domain.RemoteCmd, domain.RemoteCtrl:
			// Phone Command shortcuts become Windows Ctrl shortcuts (e.g. Cmd+Z -> Ctrl+Z).
			vk = 0x11
		case domain.RemoteOpt:
			vk = 0x12
		case domain.RemoteShift:
			vk = 0x10
		default:
			return nil, domain.ErrInvalidConfig
		}
		if !slices.Contains(keys, vk) {
			keys = append(keys, vk)
		}
	}
	if shift && !slices.Contains(keys, 0x10) {
		keys = append(keys, 0x10)
	}
	return append(keys, code), nil
}

func winTextBytes(text string) []byte {
	units := utf16.Encode([]rune(text))
	data := make([]byte, 2*len(units)+2)
	for index, unit := range units {
		binary.LittleEndian.PutUint16(data[index*2:], unit)
	}
	return data
}

func winDropFiles(path string) []byte {
	header := make([]byte, 20)
	binary.LittleEndian.PutUint32(header, 20)
	binary.LittleEndian.PutUint32(header[16:], 1)
	return append(header, winTextBytes(path+"\x00")...)
}

type winPointer struct {
	motion    [2]float64
	send      func(flags uint32, horizontal, vertical, data int32) error
	held      [2]bool
	remainder [2]float64
}

func (pointer *winPointer) warp(displays []ScreenRect, horizontal, vertical float64) error {
	absX, absY, err := winAbsolute(displays, horizontal, vertical)
	if err != nil {
		return err
	}
	if err := pointer.send(0x8000|0x4000|1, absX, absY, 0); err != nil {
		return err
	}
	pointer.motion = [2]float64{}
	return nil
}

func (pointer *winPointer) move(displays []ScreenRect, currentX, currentY, dx, dy float64) error {
	if !winFinite(dx, dy) {
		return domain.ErrInvalidConfig
	}
	stepX, restX := math.Modf(max(-400, min(400, dx)) + pointer.motion[0])
	stepY, restY := math.Modf(max(-400, min(400, dy)) + pointer.motion[1])
	if stepX != 0 || stepY != 0 {
		if err := pointer.warp(displays, currentX+stepX, currentY+stepY); err != nil {
			return err
		}
	}
	pointer.motion = [2]float64{restX, restY}
	return nil
}

func (pointer *winPointer) button(button domain.RemoteMouseButton, down bool) error {
	index, flags := 0, uint32(2)
	switch button {
	case domain.RemoteLeft:
	case domain.RemoteRight:
		index, flags = 1, 8
	default:
		return domain.ErrInvalidConfig
	}
	if pointer.held[index] == down {
		return nil
	}
	if !down {
		flags <<= 1
	}
	if err := pointer.send(flags, 0, 0, 0); err != nil {
		return err
	}
	pointer.held[index] = down
	return nil
}

func (pointer *winPointer) release() error {
	pointer.motion = [2]float64{}
	pointer.remainder = [2]float64{}
	return errors.Join(pointer.button(domain.RemoteLeft, false), pointer.button(domain.RemoteRight, false))
}

func (pointer *winPointer) scroll(dx, dy float64) error {
	if !winFinite(dx, dy) {
		return domain.ErrInvalidConfig
	}
	for index, delta := range []float64{dx, dy} {
		scaled := max(-300, min(300, delta))*3 + pointer.remainder[index]
		whole, fraction := math.Modf(scaled)
		if whole != 0 {
			flags := []uint32{0x1000, 0x800}[index]
			if err := pointer.send(flags, 0, 0, int32(whole)); err != nil {
				return err
			}
		}
		pointer.remainder[index] = fraction
	}
	return nil
}

type winRecent []int

func (recent *winRecent) order(apps []domain.RemoteAppInfo) {
	next := make(winRecent, 0, len(apps))
	for _, app := range apps {
		if app.Active {
			next = append(next, app.PID)
		}
	}
	for _, pid := range *recent {
		if !slices.Contains(next, pid) && slices.ContainsFunc(apps, func(app domain.RemoteAppInfo) bool { return app.PID == pid }) {
			next = append(next, pid)
		}
	}
	*recent = next
	rank := func(pid int) int {
		if index := slices.Index(next, pid); index >= 0 {
			return index
		}
		return len(next)
	}
	slices.SortStableFunc(apps, func(first, second domain.RemoteAppInfo) int { return rank(first.PID) - rank(second.PID) })
}
