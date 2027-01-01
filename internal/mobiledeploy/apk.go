package mobiledeploy

import (
	"regexp"
	"strconv"
	"strings"
)

var apkPackage = regexp.MustCompile(`(?m)^package: name='([^']+)' versionCode='([0-9]+)'`)
var apkSDK = regexp.MustCompile(`(?m)^sdkVersion:'(\d+)'`)

func checkAPK(output, pkg string, build int) (int, error) {
	m := apkPackage.FindStringSubmatch(output)
	sdk := apkSDK.FindStringSubmatch(output)
	if len(m) != 3 || m[1] != pkg || m[2] != strconv.Itoa(build) || build <= 0 || len(sdk) != 2 || !strings.Contains(output, "'arm64-v8a'") {
		return 0, ErrArtifact
	}
	min, e := strconv.Atoi(sdk[1])
	if min <= 0 {
		return 0, ErrArtifact
	}
	return min, e
}
