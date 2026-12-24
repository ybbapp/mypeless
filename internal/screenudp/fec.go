package screenudp

import "errors"

var errNotEnoughShards = errors.New("screenudp: not enough shards")

var expTable [512]byte
var logTable [256]byte

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		expTable[i] = byte(x)
		logTable[byte(x)] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11d
		}
	}
	for i := 255; i < len(expTable); i++ {
		expTable[i] = expTable[i-255]
	}
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return expTable[int(logTable[a])+int(logTable[b])]
}
func gfInv(a byte) byte {
	if a == 0 {
		return 0
	}
	return expTable[255-int(logTable[a])]
}

func matrix(k, n int) [][]byte {
	m := make([][]byte, n)
	for r := range m {
		m[r] = make([]byte, k)
		if r < k {
			m[r][r] = 1
		} else {
			x := byte(1)
			base := byte(r - k + 1)
			for c := 0; c < k; c++ {
				m[r][c] = x
				x = gfMul(x, base)
			}
		}
	}
	return m
}

func encodeParity(shards [][]byte, data, parity int) {
	m := matrix(data, data+parity)
	for p := 0; p < parity; p++ {
		out := shards[data+p]
		for i := range out {
			var v byte
			for d := 0; d < data; d++ {
				v ^= gfMul(m[data+p][d], shards[d][i])
			}
			out[i] = v
		}
	}
}

func invert(a [][]byte) ([][]byte, error) {
	n := len(a)
	aug := make([][]byte, n)
	for i := range aug {
		aug[i] = make([]byte, 2*n)
		copy(aug[i], a[i])
		aug[i][n+i] = 1
	}
	for c := 0; c < n; c++ {
		pivot := c
		for pivot < n && aug[pivot][c] == 0 {
			pivot++
		}
		if pivot == n {
			return nil, errNotEnoughShards
		}
		aug[c], aug[pivot] = aug[pivot], aug[c]
		inv := gfInv(aug[c][c])
		for j := range aug[c] {
			aug[c][j] = gfMul(aug[c][j], inv)
		}
		for r := 0; r < n; r++ {
			if r == c {
				continue
			}
			factor := aug[r][c]
			if factor != 0 {
				for j := 0; j < 2*n; j++ {
					aug[r][j] ^= gfMul(factor, aug[c][j])
				}
			}
		}
	}
	out := make([][]byte, n)
	for i := range out {
		out[i] = append([]byte(nil), aug[i][n:]...)
	}
	return out, nil
}

func reconstruct(shards [][]byte, present []bool, data, parity int) error {
	if len(shards) != data+parity || len(present) != len(shards) {
		return errNotEnoughShards
	}
	count := 0
	for _, ok := range present {
		if ok {
			count++
		}
	}
	if count < data {
		return errNotEnoughShards
	}
	m := matrix(data, data+parity)
	selected := make([][]byte, 0, data)
	selectedShards := make([][]byte, 0, data)
	for i, ok := range present {
		if ok {
			selected = append(selected, m[i])
			selectedShards = append(selectedShards, shards[i])
			if len(selected) == data {
				break
			}
		}
	}
	inv, err := invert(selected)
	if err != nil {
		return err
	}
	for i := 0; i < data; i++ {
		if present[i] {
			continue
		}
		shards[i] = make([]byte, len(selectedShards[0]))
		for x := range shards[i] {
			var v byte
			for d := 0; d < data; d++ {
				v ^= gfMul(inv[i][d], selectedShards[d][x])
			}
			shards[i][x] = v
		}
		present[i] = true
	}
	if parity > 0 {
		for i := data; i < data+parity; i++ {
			present[i] = true
		}
	}
	return nil
}
