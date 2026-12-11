package native

import (
	"errors"
	"runtime"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

const plainTextType = "public.utf8-plain-text"

func pasteboard() objc.ID { return send[objc.ID](class("NSPasteboard"), "generalPasteboard") }

func (d *macDesktop) clipboardRead() (string, error) {
	d.board.Lock()
	defer d.board.Unlock()
	defer autoreleasePool()()
	return goString(send[objc.ID](pasteboard(), "stringForType:", nsString(plainTextType))), nil
}

func (d *macDesktop) clipboardWrite(text string, expected *int) (*int, error) {
	d.board.Lock()
	defer d.board.Unlock()
	defer autoreleasePool()()

	board := pasteboard()
	kind, value := nsString(plainTextType), nsString(text)
	if value == 0 {
		return nil, errors.New("could not encode clipboard text")
	}
	types := send[objc.ID](class("NSArray"), "arrayWithObject:", kind)
	if expected != nil && send[int](board, "changeCount") != *expected {
		return nil, errClipboardChanged
	}
	// declareTypes returns the change count of our own write. Reading the
	// count afterward could mistake another app's write for ours.
	change := send[int](board, "declareTypes:owner:", types, objc.ID(0))
	if !send[bool](board, "setString:forType:", value, kind) {
		return &change, errors.New("could not write clipboard text")
	}
	return &change, nil
}

func (d *macDesktop) clipboardSnapshot() (clipboardSnapshot, error) {
	d.board.Lock()
	defer d.board.Unlock()
	defer autoreleasePool()()

	board := pasteboard()
	snapshot := clipboardSnapshot{change: send[int](board, "changeCount")}
	items := send[objc.ID](board, "pasteboardItems")
	for i := range send[int](items, "count") {
		item := send[objc.ID](items, "objectAtIndex:", i)
		types := send[objc.ID](item, "types")
		var flavors []clipboardFlavor
		for j := range send[int](types, "count") {
			kind := send[objc.ID](types, "objectAtIndex:", j)
			data := send[objc.ID](item, "dataForType:", kind)
			if data == 0 {
				return clipboardSnapshot{}, errors.New("could not preserve a clipboard item")
			}
			size := send[int](data, "length")
			bytes := unsafe.Slice(send[*byte](data, "bytes"), size)
			flavors = append(flavors, clipboardFlavor{kind: goString(kind), data: append([]byte(nil), bytes...)})
		}
		snapshot.items = append(snapshot.items, flavors)
	}
	if send[int](board, "changeCount") != snapshot.change {
		return clipboardSnapshot{}, errClipboardChanged
	}
	return snapshot, nil
}

func (d *macDesktop) clipboardChange() int {
	d.board.Lock()
	defer d.board.Unlock()
	defer autoreleasePool()()
	return send[int](pasteboard(), "changeCount")
}

func (d *macDesktop) clipboardRestore(snapshot clipboardSnapshot, expected int) error {
	d.board.Lock()
	defer d.board.Unlock()
	defer autoreleasePool()()

	board := pasteboard()
	if send[int](board, "changeCount") != expected {
		return nil
	}
	items := send[objc.ID](class("NSMutableArray"), "arrayWithCapacity:", len(snapshot.items))
	for _, flavors := range snapshot.items {
		item := send[objc.ID](class("NSPasteboardItem"), "new")
		send[objc.ID](item, "autorelease")
		for _, flavor := range flavors {
			data := send[objc.ID](class("NSData"), "dataWithBytes:length:", unsafe.SliceData(flavor.data), len(flavor.data))
			runtime.KeepAlive(flavor.data)
			if !send[bool](item, "setData:forType:", data, nsString(flavor.kind)) {
				return errors.New("could not recreate a clipboard item")
			}
		}
		send[objc.ID](items, "addObject:", item)
	}
	if send[int](board, "changeCount") != expected {
		return nil
	}
	send[int](board, "clearContents")
	if len(snapshot.items) != 0 && !send[bool](board, "writeObjects:", items) {
		return errors.New("could not restore clipboard items")
	}
	return nil
}
