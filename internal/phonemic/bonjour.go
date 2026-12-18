package phonemic

const bonjourServiceType = "_mypeless._tcp"

// encodeTXTRecord formats RFC 6763 DNS-SD TXT entries as length-prefixed strings.
// Entries exceeding 255 bytes are skipped to keep the record well-formed.
func encodeTXTRecord(entries []string) []byte {
	var out []byte
	for _, entry := range entries {
		if len(entry) == 0 || len(entry) > 255 {
			continue
		}
		out = append(out, byte(len(entry)))
		out = append(out, entry...)
	}
	return out
}

func bonjourTXTEntries(hostName string) []string {
	entries := []string{"v=1"}
	if hostName != "" {
		entries = append(entries, "host="+hostName)
	}
	return entries
}
