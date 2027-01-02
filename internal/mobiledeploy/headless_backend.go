package mobiledeploy

import (
	"bytes"
	"context"
	"crypto"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

var DefaultAnisetteURLs = []string{"https://ani.iloader.app", "https://ani.sidestore.io"}

type headlessBackend struct {
	s     *service
	roots *x509.CertPool
}

func (h *headlessBackend) call(ctx context.Context, command string, params, result any, events helperEvents) error {
	path, _ := h.s.helper.cached()
	if path == "" {
		return ErrUnsupported
	}
	return callHelper(ctx, path, command, params, result, events, events.challenge != nil)
}

type accountTeam struct{ TeamID, Name, Type, Status string }

func selectTeam(teams []accountTeam, preferred string) (accountTeam, bool) {
	var active, personal, individual []accountTeam
	for _, team := range teams {
		if !teamRE.MatchString(team.TeamID) || !strings.EqualFold(team.Status, "active") {
			continue
		}
		if preferred == team.TeamID {
			return team, true
		}
		active = append(active, team)
		if strings.EqualFold(team.Name, "Personal Team") || strings.EqualFold(team.Type, "Free") {
			personal = append(personal, team)
		}
		if strings.EqualFold(team.Type, "Individual") {
			individual = append(individual, team)
		}
	}
	if preferred != "" {
		return accountTeam{}, false
	}
	if len(personal) == 1 {
		return personal[0], true
	}
	if len(personal) == 0 && len(individual) == 1 {
		return individual[0], true
	}
	if len(active) == 1 {
		return active[0], true
	}
	return accountTeam{}, false
}

func anisetteURLs(custom string) []string {
	if custom != "" {
		return []string{custom}
	}
	return slices.Clone(DefaultAnisetteURLs)
}

func (h *headlessBackend) anisetteUpdate(ctx context.Context, state string) error {
	if state == "" {
		return nil
	}
	return (headlessSecrets{h.s.opts.Secrets}).write(ctx, anisetteSecret, state)
}

func (h *headlessBackend) login(ctx context.Context, email string, password []byte, customURL, preferredTeam string, challenge func(context.Context, TwoFactorChallenge) (TwoFactorSubmission, error)) (*HeadlessAccountInfo, error) {
	secrets := headlessSecrets{h.s.opts.Secrets}
	var anisetteState string
	if err := secrets.read(ctx, anisetteSecret, &anisetteState); err != nil {
		return nil, err
	}
	params := struct {
		Email         string   `json:"email"`
		Password      string   `json:"password"`
		AnisetteURLs  []string `json:"anisetteUrls"`
		AnisetteState string   `json:"anisetteStateBase64,omitempty"`
		Interactive   bool     `json:"allowInteractive2FA"`
	}{email, string(password), anisetteURLs(customURL), anisetteState, challenge != nil}
	var result struct {
		Email         string
		AnisetteState string `json:"anisetteStateBase64"`
		Session       headlessSession
		Teams         []accountTeam
	}
	events := helperEvents{challenge: challenge, anisette: func(state string) error { return h.anisetteUpdate(ctx, state) }}
	if err := h.call(ctx, "auth-login", params, &result, events); err != nil {
		return nil, h.recordAuthError(email, err)
	}
	if err := h.anisetteUpdate(ctx, result.AnisetteState); err != nil {
		return nil, err
	}
	team, ok := selectTeam(result.Teams, preferredTeam)
	if !ok || !strings.EqualFold(result.Email, email) || result.Session.ADSID == "" || result.Session.AppToken.Token == "" {
		return nil, ErrIdentity
	}
	if err := secrets.write(ctx, sessionSecret, storedSession{email, result.Session}); err != nil {
		return nil, err
	}
	return &HeadlessAccountInfo{Email: email, TeamID: team.TeamID, TeamName: team.Name, SignedInAt: h.s.opts.Now()}, nil
}

type helperDevice struct {
	UDID, Name, OSVersion, DeviceClass, ProductType, Transport, ErrorCode string
	Paired                                                                bool
}

func (h *headlessBackend) Discover(ctx context.Context, c Channel) ([]Device, error) {
	if path, ptr := h.s.helper.cached(); path != "" {
		h.s.helperStatus(HelperStatus{State: "ready", Version: ptr.Version, Progress: 100})
	} else {
		if h.s.Snapshot().Headless.Helper.State == "ready" {
			h.s.helperStatus(HelperStatus{State: "not_installed"})
		}
		return nil, ErrUnsupported
	}
	state := h.s.Snapshot().Headless
	var ids []string
	if state.Account != nil {
		ids = []string{teamBundleID(state.Account.TeamID, c)}
	} else {
		ids = []string{}
	}
	var response struct {
		USBMuxdEndpoint string
		Devices         []helperDevice
	}
	err := h.call(ctx, "devices", map[string]any{"bundleIds": ids, "includeNetwork": true}, &response, helperEvents{})
	if err != nil {
		return nil, err
	}
	var devices []Device
	positions := map[string]int{}
	for _, entry := range response.Devices {
		isIOS := entry.DeviceClass == "iPhone" || entry.DeviceClass == "iPad" || strings.HasPrefix(entry.ProductType, "iPhone") || strings.HasPrefix(entry.ProductType, "iPad")
		unpairedUnknown := !entry.Paired && entry.DeviceClass == "" && entry.ProductType == ""
		if !validDevice(IOS, entry.UDID) || (!isIOS && !unpairedUnknown) {
			continue
		}
		transport := entry.Transport
		if transport == "network" {
			transport = "wifi"
		}
		if transport != "usb" && transport != "wifi" {
			continue
		}
		name := entry.Name
		if name == "" {
			name = "iPhone"
		}
		d := Device{Platform: IOS, ID: entry.UDID, Name: name, OSVersion: entry.OSVersion, Role: "phone", Transport: transport, Online: entry.Paired}
		if !entry.Paired {
			d.ErrorKey = errorKey(ErrDeviceUnpaired)
			if entry.ErrorCode == "device_locked" {
				d.ErrorKey = errorKey(ErrDeviceLocked)
			}
		}
		if a := state.Account; a != nil {
			d.Candidates = []Candidate{{Binding: IOSBinding{TeamID: a.TeamID, CertSHA1: a.CertSHA1, Prefix: a.TeamID, BaseBundleID: teamBundleID(a.TeamID, c), Storage: "keychain", Mode: IOSModeHeadless, AccountID: a.Email}}}
		}
		if pos, exists := positions[d.ID]; exists {
			if devices[pos].Transport != "usb" && d.Transport == "usb" {
				devices[pos] = d
			}
		} else {
			positions[d.ID] = len(devices)
			devices = append(devices, d)
		}
	}
	return devices, nil
}

type helperApp struct {
	Version string
	Build   int
}

func (h *headlessBackend) lookup(ctx context.Context, device, app string) (helperApp, error) {
	var result struct {
		UDID string
		Apps map[string]helperApp
	}
	err := h.call(ctx, "lookup", map[string]any{"udid": device, "bundleIds": []string{app}}, &result, helperEvents{})
	if err != nil {
		return helperApp{}, err
	}
	if result.UDID != device || result.Apps == nil {
		return helperApp{}, ErrCommand
	}
	installed, present := result.Apps[app]
	if present && (installed.Build <= 0 || !versionRE.MatchString(installed.Version)) {
		return helperApp{}, ErrCommand
	}
	return installed, nil
}

type provisionedProfile struct {
	UUID, BundleID, CMSBase64 string
	ExpiresAt                 time.Time
}

type provisionResult struct {
	AnisetteState string `json:"anisetteStateBase64"`
	Certificate   struct {
		SHA1, TeamID string
		CertDER      string `json:"certDerBase64"`
		PrivateKey   string `json:"privateKeyPkcs8Base64"`
		NotAfter     time.Time
	}
	Profiles map[string]provisionedProfile
}

var headlessComponents = []string{"host", "keyboard"}

func (h *headlessBackend) provision(ctx context.Context, d Device, b IOSBinding, state HeadlessState) (provisionResult, error) {
	var result provisionResult
	secrets := headlessSecrets{h.s.opts.Secrets}
	var anisetteState string
	var identity storedCertificate
	var session storedSession
	for key, output := range map[string]any{anisetteSecret: &anisetteState, certSecret: &identity, sessionSecret: &session} {
		if err := secrets.read(ctx, key, output); err != nil {
			return result, err
		}
	}
	if session.Email != b.AccountID || session.ADSID == "" || session.AppToken.Token == "" {
		return result, ErrAuthRequired
	}
	if identity.TeamID != b.TeamID {
		identity = storedCertificate{}
	}
	components := []map[string]string{
		{"name": "host", "bundleId": b.BaseBundleID, "appName": "MypelessRemote"},
		{"name": "keyboard", "bundleId": b.BaseBundleID + suffix["keyboard"], "appName": "MypelessKeyboard"},
	}
	deviceName := d.Name
	if deviceName == "" {
		deviceName = "iPhone"
	}
	params := map[string]any{
		"email": b.AccountID, "teamId": b.TeamID, "machineName": "Mypeless", "anisetteUrls": anisetteURLs(state.AnisetteURL),
		"anisetteStateBase64": anisetteState, "session": session.headlessSession, "device": map[string]string{"udid": d.ID, "name": deviceName},
		"components": components, "allowRevokeCert": false,
	}
	if identity.PrivateKey != "" {
		params["privateKeyPkcs8Base64"] = identity.PrivateKey
	}
	err := h.call(ctx, "provision", params, &result, helperEvents{anisette: func(state string) error { return h.anisetteUpdate(ctx, state) }})
	if err != nil {
		return result, h.recordAuthError(b.AccountID, err)
	}
	return result, h.anisetteUpdate(ctx, result.AnisetteState)
}

func (h *headlessBackend) reauth(ctx context.Context, state HeadlessState) error {
	account := state.Account
	if state.SaveCredentials {
		var saved storedPassword
		if err := (headlessSecrets{h.s.opts.Secrets}).read(ctx, passwordSecret, &saved); err != nil {
			return err
		}
		if saved.Email == account.Email && saved.Password != "" {
			password := []byte(saved.Password)
			saved.Password = ""
			defer clear(password)
			if _, err := h.login(ctx, account.Email, password, state.AnisetteURL, account.TeamID, nil); err != nil {
				return err
			}
			return h.setReauth(false)
		}
	}
	return ErrAuthRequired
}

func (h *headlessBackend) setReauth(needs bool) error {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	if account := h.s.state.Headless.Account; account != nil && account.NeedsReauth != needs {
		account.NeedsReauth = needs
		return h.s.save()
	}
	return nil
}

func (h *headlessBackend) preparePlan(res provisionResult, b IOSBinding, j Job, now time.Time) (plan, storedCertificate, error) {
	var prepared plan
	var identity storedCertificate
	certificate := res.Certificate
	sha := strings.ToUpper(certificate.SHA1)
	if !certRE.MatchString(sha) || certificate.TeamID != b.TeamID || b.CertSHA1 != "" && b.CertSHA1 != sha || certificate.PrivateKey == "" || len(res.Profiles) != len(headlessComponents) {
		return prepared, identity, ErrIdentity
	}
	der, err := base64.StdEncoding.DecodeString(certificate.CertDER)
	if err != nil {
		return prepared, identity, ErrIdentity
	}
	ids := map[string]bool{sha: true}
	cert, _ := developmentCert(der, ids, now)
	if cert == nil || cert.Subject.OrganizationalUnit[0] != b.TeamID || !cert.NotAfter.Equal(certificate.NotAfter) {
		return prepared, identity, ErrIdentity
	}
	privateDER, err := base64.StdEncoding.DecodeString(certificate.PrivateKey)
	defer clear(privateDER)
	if err != nil {
		return prepared, identity, ErrIdentity
	}
	private, err := x509.ParsePKCS8PrivateKey(privateDER)
	signer, ok := private.(crypto.Signer)
	if err != nil || !ok {
		return prepared, identity, ErrIdentity
	}
	public, err := x509.MarshalPKIXPublicKey(signer.Public())
	if err != nil || !bytes.Equal(public, cert.RawSubjectPublicKeyInfo) {
		return prepared, identity, ErrIdentity
	}
	b.CertSHA1, b.Storage = sha, "keychain"
	var profiles []profile
	for _, component := range headlessComponents {
		entry := res.Profiles[component]
		cms, err := base64.StdEncoding.DecodeString(entry.CMSBase64)
		if err != nil || entry.BundleID != b.BaseBundleID+suffix[component] {
			return prepared, identity, ErrIdentity
		}
		m, _, err := verifyProvisionCMS(cms, h.roots, now)
		if err != nil {
			return prepared, identity, err
		}
		found := false
		for _, p := range readProfiles(m, cms, ids, now, false) {
			if p.UUID == entry.UUID && p.Expires.Equal(entry.ExpiresAt) && p.App == b.Prefix+"."+entry.BundleID {
				profiles = append(profiles, p)
				found = true
			}
		}
		if !found {
			return prepared, identity, ErrIdentity
		}
	}
	prepared, err = match(profiles, b, j.Device, j.Channel, headlessComponents, now)
	return prepared, storedCertificate{b.TeamID, sha, certificate.CertDER, certificate.PrivateKey, cert.NotAfter}, err
}

type helperBundleInputs struct {
	Entitlements string `json:"entitlementsPath"`
	Provision    string `json:"mobileprovisionPath"`
}

func (h *headlessBackend) Deploy(ctx context.Context, j Job) (Receipt, error) {
	var empty Receipt
	d := j.Device
	if !d.Managed || !d.Online || d.Role == "watch" || !validDevice(IOS, d.ID) || j.Authorize(true) != nil {
		return empty, ErrDenied
	}
	if d.Platform != IOS || d.Binding == nil || d.Binding.EffectiveMode() != IOSModeHeadless || !d.Binding.valid(j.Channel) {
		return empty, ErrIdentity
	}
	b := *d.Binding
	state := h.s.Snapshot().Headless
	if state.Account == nil || state.Account.Email != b.AccountID || state.Account.TeamID != b.TeamID {
		return empty, ErrAuthRequired
	}
	installed, err := h.lookup(ctx, d.ID, b.BaseBundleID)
	if err != nil {
		return empty, err
	}
	a, err := j.Source.Fetch(ctx, IOS, j.Channel, d.Installed)
	if err != nil {
		return empty, err
	}
	if installed.Build > a.Build || installed.Build > 0 && olderVersion(a.Version, installed.Version) || installed.Build == a.Build && installed.Version != a.Version {
		return empty, ErrArtifact
	}
	same := installed.Build == a.Build
	old := d.Installed
	if same && (old.EffectiveExpiry.IsZero() || old.AppID != b.BaseBundleID || old.Build != installed.Build || old.Version != installed.Version) && !j.Manual {
		return empty, ErrIdentity
	}
	if same && !renewalDue(j) && old.AppID == b.BaseBundleID && old.Build == installed.Build && !old.EffectiveExpiry.IsZero() {
		return empty, nil
	}
	if err := h.checkCooldown(b.AccountID); err != nil {
		return empty, err
	}
	if err := j.Reserve("headless:" + b.TeamID + ":" + b.BaseBundleID); err != nil {
		return empty, err
	}
	if err := j.Authorize(true); err != nil {
		return empty, err
	}
	res, err := h.provision(ctx, d, b, state)
	if errors.Is(err, ErrAuthRequired) {
		err = h.reauth(ctx, state)
		if err == nil {
			res, err = h.provision(ctx, d, b, state)
		}
		if errors.Is(err, ErrAuthRequired) || errors.Is(err, ErrAuth2FARequired) || errors.Is(err, ErrAuthInvalid) {
			err = errors.Join(err, h.setReauth(true))
		}
	}
	if err != nil {
		return empty, err
	}
	p, identity, err := h.preparePlan(res, b, j, j.Now())
	if err != nil {
		return empty, err
	}
	if same && !old.EffectiveExpiry.IsZero() && !extends(p, old) {
		return empty, ErrExpiry
	}
	if err = (headlessSecrets{h.s.opts.Secrets}).write(ctx, certSecret, identity); err != nil {
		return empty, err
	}
	dir, err := os.MkdirTemp("", "mypeless-headless-")
	if err != nil {
		return empty, ErrStore
	}
	defer os.RemoveAll(dir)
	if err := restrictDeployDirectory(dir); err != nil {
		return empty, ErrStore
	}
	root, err := extractedIOSRoot(dir, a, j.Channel, p)
	if err != nil {
		return empty, err
	}
	bundles := map[string]helperBundleInputs{}
	for _, component := range []string{"keyboard", "host"} {
		path := paths[component]
		info := filepath.Join(root, filepath.FromSlash(path), "Info.plist")
		data, err := readLimitedFile(info, maxPlist)
		if err != nil {
			return empty, ErrArtifact
		}
		m, err := plist(data)
		if err != nil || p.rewrite(m, component, j.Channel, a) != nil {
			return empty, ErrArtifact
		}
		inputs := helperBundleInputs{filepath.Join(dir, component+".entitlements.plist"), filepath.Join(dir, component+".mobileprovision")}
		for path, data := range map[string][]byte{info: encodePlist(m), inputs.Entitlements: encodePlist(p.entitlements(component)), inputs.Provision: p.parts[component].CMS} {
			if err := atomicWrite(path, data); err != nil {
				return empty, ErrStore
			}
		}
		bundles[path] = inputs
	}
	var signed struct {
		SignedBundles    []string
		TeamID, CertSHA1 string
	}
	err = h.call(ctx, "sign", map[string]any{"appPath": root, "certDerBase64": identity.CertDER, "privateKeyPkcs8Base64": identity.PrivateKey, "bundles": bundles}, &signed, helperEvents{})
	if err != nil {
		return empty, err
	}
	if signed.TeamID != b.TeamID || !strings.EqualFold(signed.CertSHA1, identity.CertSHA1) || len(signed.SignedBundles) != 2 || !slices.Contains(signed.SignedBundles, "") || !slices.Contains(signed.SignedBundles, paths["keyboard"]) {
		return empty, ErrIdentity
	}
	if err := j.Authorize(true); err != nil {
		return empty, err
	}
	var verified struct {
		UDID, BundleID, InstalledVersion string
		InstalledBuild                   int
	}
	err = h.call(ctx, "install", map[string]string{"udid": d.ID, "appPath": root, "bundleId": b.BaseBundleID}, &verified, helperEvents{})
	if err != nil {
		return empty, err
	}
	if verified.UDID != d.ID || verified.BundleID != b.BaseBundleID || verified.InstalledVersion != a.Version || verified.InstalledBuild != a.Build {
		return empty, ErrCommand
	}
	h.s.mu.Lock()
	if current := h.s.state.Headless.Account; current != nil && current.Email == b.AccountID {
		current.CertSHA1, current.CertNotAfter, current.NeedsReauth = identity.CertSHA1, identity.NotAfter, false
	}
	if target := h.s.find(IOS, d.ID); target != nil && target.Binding != nil && *target.Binding == *d.Binding && target.Binding.CertSHA1 == "" {
		target.Binding.CertSHA1 = identity.CertSHA1
	}
	h.s.mu.Unlock()
	receipt := Receipt{Storage: "keychain", Version: a.Version, Build: a.Build, SHA256: a.SHA256, AppID: b.BaseBundleID, VerifiedAt: j.Now(), ProfileExpiry: p.ProfileExpiry, EffectiveExpiry: p.EarliestExpiry, ProfileUUIDs: p.UUIDs, Components: map[string]time.Time{}}
	for name, p := range p.parts {
		receipt.Components[name] = p.Expires
	}
	return receipt, nil
}
