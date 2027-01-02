package mobiledeploy

import (
	"encoding/binary"
	"math"
	"slices"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

const maxPlist = 8 << 20

func binaryPlist(b []byte) (dict, error) {
	if len(b) < 41 || len(b) > maxPlist || string(b[:8]) != "bplist00" {
		return nil, ErrInvalid
	}
	t := b[len(b)-32:]
	offsetWidth, refWidth := int(t[6]), int(t[7])
	count, root, table := binary.BigEndian.Uint64(t[8:]), binary.BigEndian.Uint64(t[16:]), binary.BigEndian.Uint64(t[24:])
	end := uint64(len(b) - 32)
	if offsetWidth < 1 || offsetWidth > 8 || refWidth < 1 || refWidth > 8 || count == 0 || count > 1<<18 || root >= count || table <= 8 || table > end || count*uint64(offsetWidth) != end-table {
		return nil, ErrInvalid
	}
	starts := make([]int, int(count))
	for index := range starts {
		at := int(table) + index*offsetWidth
		offset := plistUint(b[at : at+offsetWidth])
		if offset < 8 || offset >= table {
			return nil, ErrInvalid
		}
		starts[index] = int(offset)
	}
	ordered := slices.Clone(starts)
	slices.Sort(ordered)
	ends := make(map[int]int, len(ordered))
	for index, start := range ordered {
		stop := int(table)
		if index+1 < len(ordered) {
			stop = ordered[index+1]
		}
		if stop == start {
			return nil, ErrInvalid
		}
		ends[start] = stop
	}
	decoder := binaryPlistDecoder{b, starts, ends, refWidth, 1 << 18, maxPlist, make([]bool, len(starts))}
	v, err := decoder.object(int(root), 0)
	m, ok := v.(dict)
	if err != nil || !ok {
		return nil, ErrInvalid
	}
	return m, nil
}

type binaryPlistDecoder struct {
	data                   []byte
	starts                 []int
	ends                   map[int]int
	refWidth, nodes, bytes int
	active                 []bool
}

func plistUint(b []byte) (value uint64) {
	for _, octet := range b {
		value = value<<8 | uint64(octet)
	}
	return value
}

func (d *binaryPlistDecoder) object(index, depth int) (any, error) {
	if depth > 64 || d.nodes == 0 || d.active[index] {
		return nil, ErrInvalid
	}
	d.nodes--
	d.active[index] = true
	defer func() { d.active[index] = false }()
	start := d.starts[index]
	desc := d.data[start]
	b := d.data[start+1 : d.ends[start]]
	kind, low := desc>>4, desc&15
	switch kind {
	case 0:
		if desc == 8 || desc == 9 {
			return desc == 9, nil
		}
	case 1:
		if low <= 3 && len(b) >= 1<<low {
			return int64(plistUint(b[:1<<low])), nil
		}
		if low == 4 && len(b) >= 16 {
			upper, lower := plistUint(b[:8]), int64(plistUint(b[8:16]))
			if upper == 0 && lower >= 0 || upper == math.MaxUint64 && lower < 0 {
				return lower, nil
			}
		}
	case 2:
		if low == 2 && len(b) >= 4 {
			return float64(math.Float32frombits(binary.BigEndian.Uint32(b))), nil
		}
		if low == 3 && len(b) >= 8 {
			return math.Float64frombits(binary.BigEndian.Uint64(b)), nil
		}
	case 3:
		if low == 3 && len(b) >= 8 {
			seconds := math.Float64frombits(binary.BigEndian.Uint64(b))
			if seconds >= -63113904000 && seconds < 252423993600 {
				whole, fraction := math.Modf(seconds)
				return time.Unix(978307200+int64(whole), int64(fraction*1e9)).UTC(), nil
			}
		}
	case 4, 5, 6, 7, 10, 13:
		return d.collection(kind, uint64(low), b, depth)
	}
	return nil, ErrInvalid
}

func (d *binaryPlistDecoder) collection(kind byte, count uint64, b []byte, depth int) (any, error) {
	if count == 15 {
		if len(b) == 0 || b[0] < 0x10 || b[0] > 0x13 || len(b) <= 1<<uint(b[0]&15) {
			return nil, ErrInvalid
		}
		width := 1 << (b[0] & 15)
		count, b = plistUint(b[1:1+width]), b[1+width:]
	}
	width := 1
	switch kind {
	case 6:
		width = 2
	case 10:
		width = d.refWidth
	case 13:
		width = 2 * d.refWidth
	}
	if count > uint64(len(b)/width) || count*uint64(width) > uint64(d.bytes) {
		return nil, ErrInvalid
	}
	n := int(count)
	b = b[:n*width]
	d.bytes -= len(b)
	switch kind {
	case 4:
		return slices.Clone(b), nil
	case 5, 7:
		if !utf8.Valid(b) {
			return nil, ErrInvalid
		}
		if kind == 5 {
			for _, octet := range b {
				if octet >= 128 {
					return nil, ErrInvalid
				}
			}
		}
		return string(b), nil
	case 6:
		units := make([]uint16, n)
		for index := range units {
			units[index] = binary.BigEndian.Uint16(b[index*2:])
		}
		for index := 0; index < n; index++ {
			if units[index] >= 0xd800 && units[index] <= 0xdfff {
				if units[index] > 0xdbff || index+1 == n || units[index+1] < 0xdc00 || units[index+1] > 0xdfff {
					return nil, ErrInvalid
				}
				index++
			}
		}
		return string(utf16.Decode(units)), nil
	}
	item := func(position int) (any, error) {
		at := position * d.refWidth
		ref := plistUint(b[at : at+d.refWidth])
		if ref >= uint64(len(d.starts)) {
			return nil, ErrInvalid
		}
		return d.object(int(ref), depth+1)
	}
	if kind == 10 {
		a := make([]any, n)
		for index := range a {
			v, err := item(index)
			if err != nil {
				return nil, err
			}
			a[index] = v
		}
		return a, nil
	}
	m := make(dict, n)
	for index := 0; index < n; index++ {
		v, err := item(index)
		k, ok := v.(string)
		if err != nil || !ok || m[k] != nil {
			return nil, ErrInvalid
		}
		v, err = item(n + index)
		if err != nil {
			return nil, err
		}
		m[k] = v
	}
	return m, nil
}
