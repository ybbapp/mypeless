package ui

import (
	"context"
	"errors"

	"github.com/egoist/mygo/plugins/permissionflow"
	"github.com/ybbapp/mypeless/internal/domain"
)

// PermissionService abstracts checking, requesting, and opening System Settings
// for the four macOS permissions Mypeless uses. Production builds wire
// NewPermissionFlowService (using MyGo's permissionflow + Controller for Apple Speech),
// while headless tests inject NewControllerPermissionService.
type PermissionService interface {
	CheckAll(ctx context.Context) (domain.PermissionStatus, error)
	Request(ctx context.Context, p domain.Permission) (domain.PermissionState, error)
	OpenSettings(ctx context.Context, p domain.Permission) error
}

// NewPermissionFlowService integrates github.com/egoist/mygo/plugins/permissionflow
// for Microphone, Accessibility, and Input Monitoring, and delegates Apple Speech
// Recognition (and fallback checks) to ctrl.
func NewPermissionFlowService(ctrl domain.Controller) PermissionService {
	return &permissionFlowService{ctrl: ctrl}
}

// NewControllerPermissionService delegates all permission operations to ctrl.
// Useful for headless tests where native macOS prompts must not appear.
func NewControllerPermissionService(ctrl domain.Controller) PermissionService {
	return &controllerPermissionService{ctrl: ctrl}
}

type permissionFlowService struct {
	ctrl domain.Controller
}

func mapFlowPermission(p domain.Permission) (permissionflow.Permission, bool) {
	switch p {
	case domain.PermissionMicrophone:
		return permissionflow.Microphone, true
	case domain.PermissionAccessibility:
		return permissionflow.Accessibility, true
	case domain.PermissionInputMonitoring:
		return permissionflow.InputMonitoring, true
	default:
		return "", false
	}
}

func mapFlowStatus(st permissionflow.Status, err error) domain.PermissionState {
	if errors.Is(err, errors.ErrUnsupported) {
		return domain.PermissionUnavailable
	}
	switch st {
	case permissionflow.Granted:
		return domain.PermissionGranted
	case permissionflow.Denied:
		return domain.PermissionDenied
	case permissionflow.NotDetermined:
		return domain.PermissionNotDetermined
	default:
		return domain.PermissionUnknown
	}
}

func (s *permissionFlowService) CheckAll(ctx context.Context) (domain.PermissionStatus, error) {
	var out domain.PermissionStatus
	if s.ctrl != nil {
		if st, err := s.ctrl.CheckPermissions(ctx); err == nil {
			out = st
		}
	}
	if st, err := permissionflow.Check(permissionflow.Microphone); !errors.Is(err, errors.ErrUnsupported) {
		out.Microphone = mapFlowStatus(st, err)
	} else if out.Microphone == "" {
		out.Microphone = domain.PermissionUnavailable
	}
	if st, err := permissionflow.Check(permissionflow.Accessibility); !errors.Is(err, errors.ErrUnsupported) {
		out.Accessibility = mapFlowStatus(st, err)
	} else if out.Accessibility == "" {
		out.Accessibility = domain.PermissionUnavailable
	}
	if st, err := permissionflow.Check(permissionflow.InputMonitoring); !errors.Is(err, errors.ErrUnsupported) {
		out.InputMonitoring = mapFlowStatus(st, err)
	} else if out.InputMonitoring == "" {
		out.InputMonitoring = domain.PermissionUnavailable
	}
	return out, nil
}

func (s *permissionFlowService) Request(ctx context.Context, p domain.Permission) (domain.PermissionState, error) {
	if fp, ok := mapFlowPermission(p); ok {
		st, err := permissionflow.Request(ctx, fp)
		if errors.Is(err, errors.ErrUnsupported) && s.ctrl != nil {
			return s.ctrl.RequestPermission(ctx, p)
		}
		mapped := mapFlowStatus(st, err)
		if err != nil {
			return mapped, err
		}
		// Keep controller's snapshot aware when supported.
		if s.ctrl != nil {
			_, _ = s.ctrl.CheckPermissions(ctx)
		}
		return mapped, nil
	}
	if s.ctrl != nil {
		return s.ctrl.RequestPermission(ctx, p)
	}
	return domain.PermissionUnavailable, errors.ErrUnsupported
}

func (s *permissionFlowService) OpenSettings(ctx context.Context, p domain.Permission) error {
	if fp, ok := mapFlowPermission(p); ok {
		if fp == permissionflow.Accessibility || fp == permissionflow.InputMonitoring {
			if err := permissionflow.OpenSettings(fp); err == nil || !errors.Is(err, errors.ErrUnsupported) {
				return err
			}
		} else {
			if err := permissionflow.OpenSettings(fp); err == nil || !errors.Is(err, errors.ErrUnsupported) {
				return err
			}
		}
	}
	if s.ctrl != nil {
		return s.ctrl.OpenPermissionSettings(ctx, p)
	}
	return errors.ErrUnsupported
}

// GuidePermission opens the permissionflow drag-helper guide on macOS for
// draggable TCC panes such as Accessibility and Input Monitoring.
func GuidePermission(ctx context.Context, p domain.Permission, opts permissionflow.GuideOptions) (domain.PermissionState, error) {
	fp, ok := mapFlowPermission(p)
	if !ok {
		return domain.PermissionUnknown, errors.ErrUnsupported
	}
	st, err := permissionflow.Guide(ctx, fp, opts)
	return mapFlowStatus(st, err), err
}

type controllerPermissionService struct {
	ctrl domain.Controller
}

func (s *controllerPermissionService) CheckAll(ctx context.Context) (domain.PermissionStatus, error) {
	if s.ctrl == nil {
		return domain.PermissionStatus{}, nil
	}
	return s.ctrl.CheckPermissions(ctx)
}

func (s *controllerPermissionService) Request(ctx context.Context, p domain.Permission) (domain.PermissionState, error) {
	if s.ctrl == nil {
		return domain.PermissionUnknown, nil
	}
	return s.ctrl.RequestPermission(ctx, p)
}

func (s *controllerPermissionService) OpenSettings(ctx context.Context, p domain.Permission) error {
	if s.ctrl == nil {
		return nil
	}
	return s.ctrl.OpenPermissionSettings(ctx, p)
}

func permissionStateFromStatus(st domain.PermissionStatus, p domain.Permission) domain.PermissionState {
	switch p {
	case domain.PermissionMicrophone:
		return st.Microphone
	case domain.PermissionAccessibility:
		return st.Accessibility
	case domain.PermissionInputMonitoring:
		return st.InputMonitoring
	case domain.PermissionSpeechRecognition:
		return st.SpeechRecognition
	case domain.PermissionScreenRecording:
		return st.ScreenRecording
	default:
		return domain.PermissionUnknown
	}
}

// permissionGuideStep is one page in the launch permission guide.
// Microphone, Accessibility, and Input Monitoring are always required.
// Speech Recognition is required only for Apple Speech, the default engine;
// other providers treat it as recommended. Screen Recording stays optional
// and out of this flow.
type permissionGuideStep struct {
	Perm     domain.Permission
	Required bool
}

func permissionGuideSteps(provider domain.STTProvider) []permissionGuideStep {
	speechRequired := provider == "" || provider == domain.STTAppleSpeech
	return []permissionGuideStep{
		{Perm: domain.PermissionMicrophone, Required: true},
		{Perm: domain.PermissionAccessibility, Required: true},
		{Perm: domain.PermissionInputMonitoring, Required: true},
		{Perm: domain.PermissionSpeechRecognition, Required: speechRequired},
	}
}

// permissionNeedsAttention is true when the user still has to grant a
// permission. Empty, unknown, and unavailable states do not block launch:
// a missing check must not flash the guide, and unavailable means the
// platform cannot grant it.
func permissionNeedsAttention(st domain.PermissionState) bool {
	switch st {
	case domain.PermissionDenied, domain.PermissionNotDetermined, domain.PermissionRestricted:
		return true
	default:
		return false
	}
}

func permissionStatusKnown(st domain.PermissionStatus) bool {
	return st.Microphone != "" || st.Accessibility != "" || st.InputMonitoring != "" || st.SpeechRecognition != ""
}

func missingRequiredPermissions(st domain.PermissionStatus, provider domain.STTProvider) []domain.Permission {
	var missing []domain.Permission
	for _, step := range permissionGuideSteps(provider) {
		if step.Required && permissionNeedsAttention(permissionStateFromStatus(st, step.Perm)) {
			missing = append(missing, step.Perm)
		}
	}
	return missing
}

func firstPermissionGuideStep(provider domain.STTProvider, st domain.PermissionStatus) int {
	steps := permissionGuideSteps(provider)
	fallback := -1
	for i, step := range steps {
		if !permissionNeedsAttention(permissionStateFromStatus(st, step.Perm)) {
			continue
		}
		if step.Required {
			return i
		}
		if fallback < 0 {
			fallback = i
		}
	}
	if fallback >= 0 {
		return fallback
	}
	return 0
}
