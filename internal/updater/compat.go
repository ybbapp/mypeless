package updater

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

type HealthInfo struct {
	OK               bool   `json:"ok"`
	Service          string `json:"service"`
	Version          string `json:"version"`
	MinAppVersion    string `json:"minAppVersion"`
	LatestAppVersion string `json:"latestAppVersion"`
	MinHostProtocol  int    `json:"minHostProtocol"`
}

func FetchHealth(ctx context.Context, client *http.Client, baseURL string) (HealthInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/api/health", nil)
	if err != nil {
		return HealthInfo{}, err
	}
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return HealthInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return HealthInfo{}, fmt.Errorf("health: HTTP %d", resp.StatusCode)
	}
	var health HealthInfo
	err = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&health)
	return health, err
}

var versionPattern = regexp.MustCompile(`^[vV]?(\d+)(?:\.(\d+))?(?:\.(\d+))?(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z.-]+)?$`)

func compareNumber(left, right string) int {
	left, right = strings.TrimLeft(left, "0"), strings.TrimLeft(right, "0")
	return cmp.Or(cmp.Compare(len(left), len(right)), strings.Compare(left, right))
}

func CompareSemver(left, right string) int {
	first := versionPattern.FindStringSubmatch(strings.TrimSpace(left))
	second := versionPattern.FindStringSubmatch(strings.TrimSpace(right))
	if first == nil || second == nil {
		return cmp.Compare(len(first), len(second))
	}
	for index := 1; index <= 3; index++ {
		if order := compareNumber(first[index], second[index]); order != 0 {
			return order
		}
	}
	if first[4] == "" || second[4] == "" {
		return cmp.Compare(len(second[4]), len(first[4]))
	}
	preLeft, preRight := strings.Split(first[4], "."), strings.Split(second[4], ".")
	for index := range min(len(preLeft), len(preRight)) {
		part, other := preLeft[index], preRight[index]
		numeric := strings.Trim(part, "0123456789") == ""
		otherNumeric := strings.Trim(other, "0123456789") == ""
		switch {
		case numeric && otherNumeric:
			if order := compareNumber(part, other); order != 0 {
				return order
			}
		case numeric:
			return -1
		case otherNumeric:
			return 1
		case part != other:
			return strings.Compare(part, other)
		}
	}
	return cmp.Compare(len(preLeft), len(preRight))
}

type CompatResult struct {
	Incompatible bool
	Reason       string
}

func CheckCompatibility(currentAppVersion string, currentHostProtocol int, health HealthInfo) CompatResult {
	if CompareSemver(health.MinAppVersion, currentAppVersion) > 0 {
		return CompatResult{true, "minAppVersion"}
	}
	if health.MinHostProtocol > currentHostProtocol {
		return CompatResult{true, "minHostProtocol"}
	}
	return CompatResult{}
}
