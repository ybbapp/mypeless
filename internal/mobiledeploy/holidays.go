package mobiledeploy

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

const momDates = `2026-01-01
2026-02-17
2026-02-18
2026-03-21
2026-04-03
2026-05-01
2026-05-27
2026-05-31
2026-06-01
2026-08-09
2026-08-10
2026-11-08
2026-11-09
2026-12-25
2027-01-01
2027-02-06
2027-02-07
2027-02-08
2027-03-10
2027-03-26
2027-05-01
2027-05-17
2027-05-20
2027-08-09
2027-10-28
2027-12-25
2028-01-01
2028-01-26
2028-01-27
2028-02-27
2028-02-28
2028-04-14
2028-05-01
2028-05-05
2028-05-09
2028-08-09
2028-10-17
2028-12-25
`

func holidays(extra string) map[string]bool {
	h := map[string]bool{}
	for _, line := range strings.Split(momDates+"\n"+extra, "\n") {
		v, _, _ := strings.Cut(line, "#")
		v = strings.TrimSpace(v)
		date := strings.TrimPrefix(v, "!")
		if _, e := time.Parse(time.DateOnly, date); e == nil {
			h[date] = date == v
		}
	}
	return h
}

func calendar() map[string]bool {
	home, _ := os.UserHomeDir()
	b, _ := os.ReadFile(filepath.Join(home, ".config/mypeless/sg-holidays.txt"))
	return holidays(string(b))
}
