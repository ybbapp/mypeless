package mobileapp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/updater"
)

const (
	mobileVersion            = "0.3.203"
	minExpectedHostProtocol  = 2
	minCompatibleHostVersion = "0.2.0"
)

func currentMobileVersion() string {
	var appVer string
	if mygo.App != nil {
		appVer = mygo.App.Version()
	}
	return buildinfo.ResolveVersion(appVer, mobileVersion)
}

type requirements struct {
	MinMobileVersion, LatestMobileVersion, MinAppVersion string
	MinHostProtocol                                      json.Number
}

func checkVersions(ctx context.Context, client *http.Client, origin string) requirements {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/health", nil)
	if err != nil {
		return requirements{}
	}
	response, err := client.Do(request)
	if err != nil {
		return requirements{}
	}
	defer response.Body.Close()
	var result requirements
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 32768)).Decode(&result) != nil {
		return requirements{}
	}
	return result
}

func isSemverLike(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	s = strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V")
	core, _, _ := strings.Cut(s, "+")
	core, _, _ = strings.Cut(core, "-")
	parts := strings.Split(core, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
		for i := range len(p) {
			if p[i] < '0' || p[i] > '9' {
				return false
			}
		}
	}
	return true
}

func compareVersions(left, right string) (int, bool) {
	if !isSemverLike(left) || !isSemverLike(right) {
		return 0, false
	}
	return updater.CompareSemver(left, right), true
}

func older(current, required string) bool {
	order, ok := compareVersions(current, required)
	return ok && order < 0
}

func formatDisplayVersion(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	trimmed = strings.TrimPrefix(strings.TrimPrefix(trimmed, "v"), "V")
	if trimmed == "" {
		return ""
	}
	return "v" + trimmed
}

func (versions requirements) banners(info event) []string {
	var messages []string
	ver := currentMobileVersion()
	if older(ver, versions.MinMobileVersion) {
		messages = append(messages, "手机端版本过旧，请更新 Mypeless App")
	} else if older(ver, versions.LatestMobileVersion) {
		messages = append(messages, "手机端有新版本 "+versions.LatestMobileVersion+"，请更新")
	}
	if info.UpdateReadyVersion != "" {
		messages = append(messages, "电脑端新版本已下载完成，请重启更新")
	} else if older(info.AppVersion, versions.MinAppVersion) || older(info.ProtocolVersion.String(), versions.MinHostProtocol.String()) {
		messages = append(messages, "电脑端 Mypeless 版本过旧，请更新电脑端 App")
	}
	return messages
}
