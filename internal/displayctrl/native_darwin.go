//go:build darwin && !ios

package displayctrl

import (
	"github.com/ebitengine/purego"
	"sync"
	"sync/atomic"
)

func framework(group, name string) uintptr {
	h, _ := purego.Dlopen("/System/Library/"+group+"Frameworks/"+name+".framework/"+name, purego.RTLD_LAZY|purego.RTLD_LOCAL)
	return h
}

var (
	cf    = framework("", "CoreFoundation")
	cg    = framework("", "CoreGraphics")
	cs    = framework("", "ColorSync")
	ioKit = framework("", "IOKit")
	ds    = framework("Private", "DisplayServices")
)

func symbol(h uintptr, name string) uintptr {
	if h == 0 {
		return 0
	}
	p, _ := purego.Dlsym(h, name)
	return p
}

func bind[T any](h uintptr, name string) T {
	var f T
	if p := symbol(h, name); p != 0 {
		purego.RegisterFunc(&f, p)
	}
	return f
}

var copyWord = bind[func(*uintptr, uintptr, uintptr) uintptr](purego.RTLD_DEFAULT, "memcpy")

func constant(h uintptr, key string) uintptr {
	var v uintptr
	if p := symbol(h, key); p != 0 {
		copyWord(&v, p, 8)
	}
	return v
}

const utf8 = 0x08000100

var (
	releaseCF  = bind[func(uintptr)](cf, "CFRelease")
	getString  = bind[func(uintptr, *byte, int64, uint32) bool](cf, "CFStringGetCString")
	makeString = bind[func(uintptr, string, uint32) uintptr](cf, "CFStringCreateWithCString")
	uuidString = bind[func(uintptr, uintptr) uintptr](cf, "CFUUIDCreateString")
	lookup     = bind[func(uintptr, uintptr) uintptr](cf, "CFDictionaryGetValue")
	makeDict   = bind[func(uintptr, *uintptr, *uintptr, int64, uintptr, uintptr) uintptr](cf, "CFDictionaryCreate")
	trueCF     = constant(cf, "kCFBooleanTrue")
	nullCF     = constant(cf, "kCFNull")
	keyOps     = symbol(cf, "kCFTypeDictionaryKeyCallBacks")
	valueOps   = symbol(cf, "kCFTypeDictionaryValueCallBacks")
)

func release(ref uintptr) {
	if ref != 0 {
		releaseCF(ref)
	}
}

func str(ref uintptr) string {
	var b [8192]byte
	if ref == 0 || !getString(ref, &b[0], int64(len(b)), utf8) {
		return ""
	}
	for i, v := range b {
		if v == 0 {
			return string(b[:i])
		}
	}
	return ""
}

func get(dict, key uintptr) uintptr {
	if dict == 0 || key == 0 {
		return 0
	}
	return lookup(dict, key)
}

func dict(k, v uintptr) uintptr {
	if k == 0 || v == 0 {
		return 0
	}
	return makeDict(0, &k, &v, 1, keyOps, valueOps)
}

var tokens atomic.Uint64
var callbacks sync.Map

func register(v any) uintptr {
	id := uintptr(tokens.Add(1))
	callbacks.Store(id, v)
	return id
}

type native struct{ tables map[string]*table }

func platform() backend {
	if cf == 0 || cg == 0 || createUUID == nil {
		return nil
	}
	return &native{tables: make(map[string]*table)}
}
