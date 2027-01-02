package mobiledeploy

import (
	"context"
	"errors"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

var shortDigits = regexp.MustCompile(`^[0-9]{2}$`)
var factorCode = regexp.MustCompile(`^[0-9]{6}$`)
var maskedNumber = regexp.MustCompile(`^(\+[0-9]{1,4}[ -]?)?[•*●xX() -]{2,28}[0-9]{0,4}$`)

func validHeadlessEmail(email string) bool {
	if len(email) > 254 || email != strings.ToLower(email) || strings.ContainsFunc(email, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return false
	}
	address, err := mail.ParseAddress(email)
	return err == nil && address.Address == email && address.Name == ""
}

func validAnisetteURL(address string) bool {
	if address == "" {
		return true
	}
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(address, "\\#") {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost")
}

func (s *service) headlessOperation(parent context.Context, login bool) (context.Context, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.opts.Secrets == nil || s.helper == nil {
		return nil, nil, ErrUnsupported
	}
	if err := parent.Err(); err != nil {
		return nil, nil, err
	}
	if s.failed || s.ctx.Err() != nil {
		return nil, nil, ErrStore
	}
	if s.state.Busy {
		return nil, nil, ErrBusy
	}
	ctx, cancel := context.WithCancel(s.ctx)
	stop := context.AfterFunc(parent, cancel)
	s.cancel = cancel
	if login {
		s.loginCancel = cancel
	}
	s.state.Busy = true
	s.wg.Add(1)
	s.notify()
	return ctx, func() {
		defer s.wg.Done()
		stop()
		cancel()
		s.mu.Lock()
		defer s.mu.Unlock()
		s.cancel, s.loginCancel, s.factor = nil, nil, nil
		s.state.Headless.Pending2FA = nil
		s.state.Busy = false
		if s.state.Headless.Helper.State == "downloading" || s.state.Headless.Helper.State == "verifying" {
			s.state.Headless.Helper = HelperStatus{State: "not_installed"}
		}
		s.notify()
	}, nil
}

func (s *service) helperStatus(status HelperStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Headless.Helper != status {
		s.state.Headless.Helper = status
		s.notify()
	}
}

func (s *service) probeUSBMux(ctx context.Context, probe func(context.Context) USBMuxStatus) bool {
	if s.opts.USBMuxProbe != nil {
		probe = s.opts.USBMuxProbe
	}
	status := probe(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Headless.USBMux != status {
		s.state.Headless.USBMux = status
		s.notify()
	}
	return status.Available
}

func (s *service) EnsureHelper(parent context.Context) error {
	ctx, done, err := s.headlessOperation(parent, false)
	if err != nil {
		return err
	}
	defer done()
	_, err = s.helper.ensure(ctx, s.helperStatus)
	return err
}

func (s *service) StartHeadlessLogin(parent context.Context, request HeadlessLoginRequest) error {
	if !request.AcknowledgedAltIDRisk {
		return ErrDenied
	}
	email := strings.ToLower(strings.TrimSpace(request.Email))
	if !validHeadlessEmail(email) || request.Password == "" || !validAnisetteURL(request.AnisetteURL) {
		return ErrInvalid
	}
	ctx, done, err := s.headlessOperation(parent, true)
	if err != nil {
		return err
	}
	defer done()
	password := []byte(request.Password)
	request.Password = ""
	defer clear(password)
	if err := s.headless.checkCooldown(email); err != nil {
		return err
	}
	if path, pointer := s.helper.cached(); path == "" {
		if _, err := s.helper.ensure(ctx, s.helperStatus); err != nil {
			return err
		}
	} else {
		s.helperStatus(HelperStatus{State: "ready", Version: pointer.Version, Progress: 100})
	}
	state := s.Snapshot().Headless
	secrets := headlessSecrets{s.opts.Secrets}
	owner := s.anisetteOwner
	if state.Account != nil {
		owner = state.Account.Email
	}
	if owner != email {
		if err := s.clearHeadless(ctx); err != nil {
			return err
		}
	}
	s.anisetteOwner = email
	if !request.SaveCredentials {
		if err := secrets.remove(ctx, passwordSecret); err != nil {
			return err
		}
		s.mu.Lock()
		s.state.Headless.SaveCredentials = false
		err = s.save()
		s.mu.Unlock()
		if err != nil {
			return err
		}
	}
	url := state.AnisetteURL
	if request.AnisetteURL != "" {
		url = request.AnisetteURL
	}
	account, err := s.headless.login(ctx, email, password, url, "", s.awaitFactor)
	if err != nil {
		return err
	}
	if request.SaveCredentials {
		if err := secrets.write(ctx, passwordSecret, storedPassword{email, string(password)}); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if state.Account != nil && state.Account.Email == email && state.Account.TeamID == account.TeamID {
		account.CertSHA1, account.CertNotAfter = state.Account.CertSHA1, state.Account.CertNotAfter
	}
	s.state.Headless.Account = account
	s.state.Headless.SaveCredentials = request.SaveCredentials
	return s.save()
}

func (s *service) awaitFactor(ctx context.Context, challenge TwoFactorChallenge) (TwoFactorSubmission, error) {
	s.mu.Lock()
	factor := make(chan TwoFactorSubmission, 1)
	s.factor = factor
	s.state.Headless.Pending2FA = &challenge
	s.notify()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.factor = nil
		s.state.Headless.Pending2FA = nil
		s.notify()
	}()
	select {
	case <-ctx.Done():
		return TwoFactorSubmission{}, ctx.Err()
	case submission := <-factor:
		return submission, nil
	}
}

func (s *service) SubmitHeadless2FA(ctx context.Context, submission TwoFactorSubmission) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.factor == nil || s.state.Headless.Pending2FA == nil {
		return ErrInvalid
	}
	switch submission.Action {
	case "submit_code":
		if !factorCode.MatchString(submission.Code) {
			return ErrInvalid
		}
	case "send_sms":
		if submission.NumberID == 0 {
			return ErrInvalid
		}
	case "send_to_devices", "resend_code", "abort":
	default:
		return ErrInvalid
	}
	if submission.Action != "submit_code" {
		submission.Code = ""
	}
	if submission.Action != "send_sms" {
		submission.NumberID = 0
	}
	select {
	case s.factor <- submission:
		s.factor = nil
		s.state.Headless.Pending2FA = nil
		s.notify()
		return nil
	default:
		return ErrBusy
	}
}

func (s *service) CancelHeadlessLogin() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loginCancel != nil {
		s.loginCancel()
	}
	return nil
}

func (s *service) clearHeadless(ctx context.Context) error {
	if err := (headlessSecrets{s.opts.Secrets}).purge(ctx); err != nil {
		return err
	}
	s.anisetteOwner = ""
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.Headless.Account = nil
	s.state.Headless.SaveCredentials = false
	for index := range s.state.Devices {
		d := &s.state.Devices[index]
		d.Candidates = slices.DeleteFunc(d.Candidates, func(candidate Candidate) bool { return candidate.Binding.EffectiveMode() == IOSModeHeadless })
		if d.Binding != nil && d.Binding.EffectiveMode() == IOSModeHeadless {
			s.remember(d)
			d.Binding, d.Managed, d.Installed = nil, false, Receipt{}
		}
	}
	return s.save()
}

func (s *service) LogoutHeadless(parent context.Context) error {
	ctx, done, err := s.headlessOperation(parent, false)
	if err != nil {
		return err
	}
	defer done()
	return s.clearHeadless(ctx)
}

func (s *service) SetAnisetteURL(address string) error {
	if s.opts.Secrets == nil || s.helper == nil {
		return ErrUnsupported
	}
	if !validAnisetteURL(address) {
		return ErrInvalid
	}
	return s.change(func() error { s.state.Headless.AnisetteURL = address; return nil })
}

func (s *service) SetSaveHeadlessCredentials(parent context.Context, enabled bool, password string) error {
	ctx, done, err := s.headlessOperation(parent, false)
	if err != nil {
		return err
	}
	defer done()
	secrets := headlessSecrets{s.opts.Secrets}
	if enabled {
		account := s.Snapshot().Headless.Account
		if account == nil || password == "" {
			return ErrInvalid
		}
		err = secrets.write(ctx, passwordSecret, storedPassword{account.Email, password})
	} else {
		err = secrets.remove(ctx, passwordSecret)
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.Headless.SaveCredentials = enabled
	return s.save()
}

func (h *headlessBackend) checkCooldown(email string) error {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	if attempt, exists := h.s.state.Attempts["headless:auth:"+email]; exists && h.s.opts.Now().Before(attempt.Add(6*time.Hour)) {
		return ErrCooldown
	}
	return nil
}

func (h *headlessBackend) recordAuthError(email string, err error) error {
	for _, sentinel := range []error{ErrAuth2FARequired, ErrAuthInvalid, ErrAccountLocked, ErrAnisetteResync, ErrGSARateLimited, ErrAppIDLimit} {
		if errors.Is(err, sentinel) {
			h.s.mu.Lock()
			h.s.state.Attempts["headless:auth:"+email] = h.s.opts.Now()
			saveErr := h.s.save()
			h.s.mu.Unlock()
			return errors.Join(err, saveErr)
		}
	}
	return err
}
