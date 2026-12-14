package native

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestWindowsChords(test *testing.T) {
	for _, sample := range []struct {
		key  string
		mods []domain.RemoteModifier
		want []uint16
	}{
		{"z", []domain.RemoteModifier{domain.RemoteCmd, domain.RemoteCtrl}, []uint16{17, 'Z'}},
		{"tab", []domain.RemoteModifier{domain.RemoteOpt, domain.RemoteShift}, []uint16{18, 16, 9}},
		{"pageup", nil, []uint16{33}}, {"delete", nil, []uint16{46}}, {"7", nil, []uint16{'7'}},
		{"?", nil, []uint16{16, 0xbf}}, {"\\", nil, []uint16{0xdc}}, {"+", nil, []uint16{16, 0xbb}},
	} {
		keys, err := winChord(sample.key, sample.mods)
		if err != nil || !slices.Equal(keys, sample.want) {
			test.Errorf("%q: %v, %v", sample.key, keys, err)
		}
	}
	for char := 32; char <= 126; char++ {
		if _, err := winChord(string(rune(char)), nil); err != nil {
			test.Errorf("missing %q", rune(char))
		}
	}
	if _, err := winChord("invalid", nil); err == nil {
		test.Error("accepted unknown key")
	}
	if _, err := winChord("c", []domain.RemoteModifier{"unknown"}); err == nil {
		test.Error("accepted unknown modifier")
	}
}

func TestWindowsFileDrop(test *testing.T) {
	data := winDropFiles(`C:\中😀`)
	if binary.LittleEndian.Uint32(data) != 20 || !bytes.Equal(data[4:16], make([]byte, 12)) || binary.LittleEndian.Uint32(data[16:]) != 1 {
		test.Fatalf("DROPFILES header %x", data[:20])
	}
	want := []byte{'C', 0, ':', 0, '\\', 0, 0x2d, 0x4e, 0x3d, 0xd8, 0, 0xde, 0, 0, 0, 0}
	if !bytes.Equal(data[20:], want) {
		test.Fatalf("path %x, want %x", data[20:], want)
	}
}

func TestWindowsVirtualDesktop(test *testing.T) {
	displays := []ScreenRect{{-1920, -100, 1920, 1080, false}, {0, 0, 2560, 1440, true}}
	for _, sample := range [][4]int32{{-3000, -450, -1920, -100}, {4000, 1600, 2559, 1439}, {120, -15, 120, 0}, {5, -80, -1, -80}, {-1, 0, -1, 0}, {0, 0, 0, 0}} {
		horizontal, vertical, err := winAbsolute(displays, float64(sample[0]), float64(sample[1]))
		pixelX, pixelY := horizontal*4480/65536-1920, vertical*1540/65536-100
		if err != nil || pixelX != sample[2] || pixelY != sample[3] {
			test.Errorf("%v -> %d,%d: %v", sample, pixelX, pixelY, err)
		}
	}
	if _, _, err := winAbsolute(displays, math.NaN(), 0); err == nil {
		test.Error("accepted NaN")
	}
	if _, _, err := winAbsolute(nil, 0, 0); err == nil {
		test.Error("accepted empty desktop")
	}
}

func TestWindowsDrag(test *testing.T) {
	displays := []ScreenRect{{-1024, 0, 1024, 1024, false}, {0, 0, 1024, 1024, true}}
	var positions [][2]int32
	pointer := winPointer{send: func(flags uint32, horizontal, vertical, data int32) error {
		if flags == 0xc001 {
			positions = append(positions, [2]int32{horizontal/32 - 1024, vertical / 64})
		}
		return nil
	}}
	if err := pointer.button(domain.RemoteLeft, true); err != nil {
		test.Fatal(err)
	}
	for range 4 {
		if err := pointer.move(displays, -1, 500, 0.25, 0); err != nil {
			test.Fatal(err)
		}
	}
	if err := pointer.move(displays, 0, 500, -800, 700); err != nil {
		test.Fatal(err)
	}
	if !pointer.held[0] || !slices.Equal(positions, [][2]int32{{0, 500}, {-400, 900}}) {
		test.Fatalf("drag %v, held %v", positions, pointer.held)
	}
}

func TestWindowsPointerBackend(test *testing.T) {
	var events [][2]int32
	fail := true
	pointer := winPointer{send: func(flags uint32, horizontal, vertical, data int32) error {
		events = append(events, [2]int32{int32(flags), data})
		if flags == 4 && fail {
			fail = false
			return errors.New("busy")
		}
		return nil
	}}
	for _, button := range []domain.RemoteMouseButton{domain.RemoteLeft, domain.RemoteLeft, domain.RemoteRight} {
		if err := pointer.button(button, true); err != nil {
			test.Fatal(err)
		}
	}
	if pointer.release() == nil || pointer.held != [2]bool{true, false} {
		test.Fatal("release must preserve failed button and try the other one")
	}
	if err := pointer.release(); err != nil {
		test.Fatal(err)
	}
	for range 4 {
		if err := pointer.scroll(0.125, -0.125); err != nil {
			test.Fatal(err)
		}
	}
	if pointer.scroll(math.Inf(1), 0) == nil {
		test.Fatal("accepted infinite scroll")
	}
	want := [][2]int32{{2, 0}, {8, 0}, {4, 0}, {16, 0}, {4, 0}, {0x1000, 1}, {0x800, -1}}
	if !slices.Equal(events, want) {
		test.Errorf("events %v, want %v", events, want)
	}
}

func TestWindowsWindowOrder(test *testing.T) {
	recent := winRecent{4, 3, 99}
	apps := []domain.RemoteAppInfo{{PID: 1}, {PID: 2}, {PID: 3, Active: true}, {PID: 4}}
	recent.order(apps)
	if !slices.Equal(recent, winRecent{3, 4}) {
		test.Fatal(recent)
	}
	for index, pid := range []int{3, 4, 1, 2} {
		if apps[index].PID != pid {
			test.Fatal(apps)
		}
	}
}
