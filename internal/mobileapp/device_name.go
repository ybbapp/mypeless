package mobileapp

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// sanitizeDeviceName keeps the signed signaling field safe and within the
// server's byte limit without cutting a multi-byte UTF-8 character.
func sanitizeDeviceName(raw string) string {
	raw = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == 0 {
			return -1
		}
		if unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, raw)
	clean := strings.Join(strings.Fields(raw), " ")
	if len(clean) <= 256 {
		return clean
	}
	clean = clean[:256]
	for !utf8.ValidString(clean) {
		clean = clean[:len(clean)-1]
	}
	return strings.TrimSpace(clean)
}

func androidBrandModel(brand, model string) string {
	brand, model = strings.TrimSpace(brand), strings.TrimSpace(model)
	if brand == "" {
		if model == "" {
			return "Android"
		}
		return model
	}
	if model == "" {
		return brand
	}
	if strings.HasPrefix(strings.ToLower(model), strings.ToLower(brand)) {
		return model
	}
	return brand + " " + model
}

func formatDeviceNames(names, ids []string) []string {
	out := append([]string(nil), names...)
	counts := make(map[string]int)
	for _, name := range names {
		counts[name]++
	}
	for i, name := range names {
		if counts[name] < 2 || i >= len(ids) || ids[i] == "" {
			continue
		}
		digits := 4
		for ; digits < len(ids[i]); digits += 2 {
			collision := false
			for j, other := range ids {
				if j != i && names[j] == name && len(other) >= digits && other[len(other)-digits:] == ids[i][len(ids[i])-digits:] {
					collision = true
					break
				}
			}
			if !collision {
				break
			}
		}
		if digits > len(ids[i]) {
			digits = len(ids[i])
		}
		out[i] = name + " · " + ids[i][len(ids[i])-digits:]
	}
	return out
}
