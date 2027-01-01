package mobiledeploy

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/ybbapp/mypeless/internal/updater"
)

type githubSource struct{ dir string }

var client = &http.Client{Timeout: 3 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
	if len(via) > 5 || r.URL.Scheme != "https" || r.URL.User != nil {
		return ErrArtifact
	}
	switch r.URL.Host {
	case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
		return nil
	}
	return ErrArtifact
}}

func get(ctx context.Context, url string) (io.ReadCloser, error) {
	req, e := http.NewRequestWithContext(ctx, "GET", url, nil)
	if e != nil {
		return nil, e
	}
	r, e := client.Do(req)
	if e != nil {
		return nil, e
	}
	if r.StatusCode != 200 {
		r.Body.Close()
		return nil, ErrOffline
	}
	return r.Body, nil
}

func (s *githubSource) Fetch(ctx context.Context, p string, c Channel, old Receipt) (Artifact, error) {
	var a Artifact
	if c != Release {
		return a, ErrDev
	}
	if e := os.MkdirAll(s.dir, 0700); e != nil {
		return a, e
	}
	info, e := os.Lstat(s.dir)
	if e != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return a, ErrStore
	}
	pub, e := updater.ParsePublicKey(updater.DefaultPublicKey)
	if e != nil {
		return a, e
	}
	if p == Android {
		url, e := updater.AndroidManifestURL(ctx, client, "", "release", "")
		if e != nil {
			return a, e
		}
		apk, e := updater.FetchAndroidArtifact(ctx, client, url, updater.DefaultPublicKey, updater.AndroidTargetArm64)
		if e != nil {
			return a, e
		}
		if apk.VersionCode <= 0 || apk.Size <= 0 || apk.Size > updater.MaxAndroidAPKSize || !versionRE.MatchString(apk.Version) || apk.URL != releases+"v"+apk.Version+"/mypeless-remote-"+apk.Version+".apk" {
			return a, ErrArtifact
		}
		a.Build, a.Version, a.SHA256 = apk.VersionCode, apk.Version, apk.SHA256
		a.Path = filepath.Join(s.dir, a.SHA256+".apk")
		return a, download(ctx, apk.URL, a, apk.Size, apk)
	}
	r, e := get(ctx, "https://github.com/"+updater.DefaultGitHubRepo+"/releases/latest/download/update-ios-unsigned.json")
	if e == nil {
		defer r.Close()
		data, err := io.ReadAll(io.LimitReader(r, updater.MaxManifestSize+1))
		if err == nil {
			m, err := verifyManifest(data, pub, c)
			if err != nil {
				return a, err
			}
			a = s.iosArtifact(m)
			if a.Build < old.Build || a.Build == old.Build && old.SHA256 != "" && old.SHA256 != a.SHA256 {
				return a, ErrArtifact
			}
			if e = download(ctx, m.URL, a, m.Size, nil); e == nil {
				return a, atomicWrite(a.Path+".json", data)
			}
		}
	}
	if old.Build == 0 || len(old.SHA256) != 64 || !hashRE.MatchString(old.SHA256) {
		return a, ErrOffline
	}
	data, e := os.ReadFile(filepath.Join(s.dir, old.SHA256+".ipa.json"))
	if e != nil {
		return a, ErrOffline
	}
	m, e := verifyManifest(data, pub, c)
	if e != nil {
		return a, e
	}
	a = s.iosArtifact(m)
	if a.Build != old.Build || a.Version != old.Version || a.SHA256 != old.SHA256 || !verified(a.Path, m.Size, a.SHA256, nil) {
		return a, ErrArtifact
	}
	return a, nil
}

func (s *githubSource) iosArtifact(m manifest) Artifact {
	build, _ := strconv.Atoi(string(m.BuildNumber))
	return Artifact{Path: filepath.Join(s.dir, m.SHA256+".ipa"), Version: m.Version, Build: build, SHA256: m.SHA256, Components: m.Components}
}
