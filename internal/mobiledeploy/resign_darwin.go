//go:build darwin && !ios

package mobiledeploy

import (
	"bytes"
	"context"
	"crypto/sha1"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
)

const codesign = "/usr/bin/codesign"

func sign(ctx context.Context, path, sha, ent string) error {
	args := []string{"--force", "--sign", sha}
	if ent != "" {
		args = append(args, "--entitlements", ent, "--generate-entitlement-der")
	}
	if _, e := run(ctx, codesign, append(args, path)...); e != nil {
		return e
	}
	_, e := run(ctx, codesign, "--verify", "--strict", path)
	return e
}

func resign(ctx context.Context, dir string, a Artifact, c Channel, p plan) (string, error) {
	if e := extract(a.Path, dir); e != nil {
		return "", e
	}
	entries, e := os.ReadDir(filepath.Join(dir, "Payload"))
	expected := "Mypeless Remote.app"
	if c == Dev {
		expected = "Mypeless Remote Beta.app"
	}
	if e != nil || len(entries) != 1 || !entries[0].IsDir() || entries[0].Name() != expected {
		return "", ErrArtifact
	}
	root := filepath.Join(dir, "Payload", entries[0].Name())
	if e = p.prune(root, a.Components); e != nil {
		return "", e
	}
	var libs []string
	e = filepath.WalkDir(root, func(path string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		switch filepath.Ext(path) {
		case ".framework", ".dylib":
			libs = append(libs, path)
		}
		return nil
	})
	if e != nil {
		return "", e
	}
	sort.Slice(libs, func(i, j int) bool { return len(libs[i]) > len(libs[j]) })
	for _, lib := range libs {
		if e = sign(ctx, lib, p.Binding.CertSHA1, ""); e != nil {
			return "", e
		}
	}
	for i, name := range []string{"watch", "liveactivity", "share", "keyboard", "host"} {
		prof, ok := p.parts[name]
		if !ok {
			continue
		}
		bundle := filepath.Join(root, paths[name])
		info := filepath.Join(bundle, "Info.plist")
		data, e := run(ctx, "/usr/bin/plutil", "-convert", "xml1", "-o", "-", info)
		if e != nil {
			return "", e
		}
		m, e := plist(data)
		if e != nil || p.rewrite(m, name, c, a) != nil {
			return "", ErrArtifact
		}
		ent := p.entitlements(name)
		entFile := filepath.Join(dir, name+".plist")
		embedded := filepath.Join(bundle, "embedded.mobileprovision")
		for path, content := range map[string][]byte{info: encodePlist(m), entFile: encodePlist(ent), embedded: prof.CMS} {
			if e = atomicWrite(path, content); e != nil {
				return "", e
			}
		}
		if e = sign(ctx, bundle, p.Binding.CertSHA1, entFile); e != nil {
			return "", e
		}
		prefix := filepath.Join(dir, "cert"+strconv.Itoa(i))
		raw, e := run(ctx, codesign, "-d", "--entitlements", "-", "--xml", "--extract-certificates="+prefix, bundle)
		if e != nil {
			return "", e
		}
		actual, e := plist(raw)
		if e != nil || !reflect.DeepEqual(actual, ent) {
			return "", ErrIdentity
		}
		der, e := os.ReadFile(prefix + "0")
		if e != nil || fmt.Sprintf("%X", sha1.Sum(der)) != prof.Cert {
			return "", ErrIdentity
		}
		signedInfo, e := os.ReadFile(info)
		if e != nil || !bytes.Equal(signedInfo, encodePlist(m)) {
			return "", ErrIdentity
		}
		cms, e := os.ReadFile(embedded)
		if e != nil || !bytes.Equal(cms, prof.CMS) {
			return "", ErrIdentity
		}
	}
	_, e = run(ctx, codesign, "--verify", "--strict", "--deep", root)
	return root, e
}
