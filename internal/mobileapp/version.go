package mobileapp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/ybbapp/mypeless/internal/buildinfo"
)

const mobileVersion = "0.3.201"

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

func older(current, required string) bool {
	parse := func(raw string) ([3]int, bool, bool) {
		var numbers [3]int
		core, _, _ := strings.Cut(strings.TrimPrefix(raw, "v"), "+")
		core, _, pre := strings.Cut(core, "-")
		for index, part := range strings.Split(core, ".") {
			value, err := strconv.Atoi(part)
			if err != nil || value < 0 || index >= len(numbers) {
				return numbers, false, false
			}
			numbers[index] = value
		}
		return numbers, pre, true
	}
	left, pre, valid := parse(current)
	right, otherPre, ok := parse(required)
	if !valid || !ok {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return left[index] < right[index]
		}
	}
	return pre && !otherPre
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
