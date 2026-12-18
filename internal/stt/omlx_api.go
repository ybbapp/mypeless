package stt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func (m *OMLXManager) ImportSystemOMLX(ctx context.Context) (baseURL, apiKey string, err error) {
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	dir := filepath.Join(m.home(), ".omlx")
	return omlxURL(readOMLXPort(dir)), readLocalOMLXAPIKey(dir), nil
}

func (m *OMLXManager) engine() *OMLX {
	engine := NewOMLX(m.secrets, WithHTTPClient(m.client))
	engine.homeDir = m.homeDir
	return engine
}

func decodeOMLX(resp *http.Response, out any) error {
	const limit = 8 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if len(raw) > limit {
		return errors.New("oMLX: response too large")
	}
	return json.Unmarshal(raw, out)
}

func (e *OMLX) admin(ctx context.Context, base *url.URL, headers http.Header, method, path string, body []byte, result any) error {
	target := *base
	target.RawPath = "/admin/api/" + path
	target.Path, _ = url.PathUnescape(target.RawPath)
	target.RawQuery = ""
	var contentType string
	var reader io.Reader
	if len(body) > 0 {
		contentType = "application/json"
		reader = bytes.NewReader(body)
	}
	resp, err := e.request(ctx, method, &target, headers, contentType, reader)
	if err != nil {
		return omlxRequestError(err)
	}
	defer resp.Body.Close()
	if decodeOMLX(resp, result) != nil {
		return errors.New("oMLX: invalid admin JSON response")
	}
	return nil
}

func (e *OMLX) tasks(ctx context.Context, base *url.URL, headers http.Header) []OMLXDownloadTask {
	var payload struct {
		Tasks []OMLXDownloadTask `json:"tasks"`
	}
	if e.admin(ctx, base, headers, http.MethodGet, "hf/tasks", nil, &payload) != nil {
		return nil
	}
	return payload.Tasks
}

var errNotOMLX = fmt.Errorf("%w: not oMLX; another service may be using this port", domain.ErrInvalidConfig)

func (e *OMLX) models(ctx context.Context, base *url.URL, headers http.Header) ([]OMLXModelInfo, error) {
	resp, err := e.request(ctx, http.MethodGet, endpointAt(base, "/v1", openAIRoute, "/models"), headers, "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var list struct {
		Data []OMLXModelInfo `json:"data"`
	}
	if decodeOMLX(resp, &list) != nil || list.Data == nil {
		return nil, errNotOMLX
	}
	identified := false
	for _, item := range list.Data {
		if strings.TrimSpace(item.ID) == "" {
			return nil, errNotOMLX
		}
		if strings.EqualFold(item.OwnedBy, "omlx") || strings.EqualFold(item.ModelType, "audio_stt") {
			identified = true
		}
	}
	if !identified && e.tasks(ctx, base, headers) == nil {
		return nil, errNotOMLX
	}
	return list.Data, nil
}

func (e *OMLX) enrich(ctx context.Context, base *url.URL, headers http.Header, models []OMLXModelInfo) {
	index := map[string]*OMLXModelInfo{}
	for pos := range models {
		index[models[pos].ID] = &models[pos]
	}
	for _, path := range []string{"models", "hf/models"} {
		var result struct {
			Models []struct {
				OMLXModelInfo
				Name     string `json:"name"`
				ModelID  string `json:"model_id"`
				IsLoaded bool   `json:"is_loaded"`
				Size     int64  `json:"size"`
			} `json:"models"`
		}
		if e.admin(ctx, base, headers, http.MethodGet, path, nil, &result) != nil {
			continue
		}
		for _, item := range result.Models {
			model := index[configValue(item.ID, configValue(item.ModelID, item.Name))]
			if model == nil {
				continue
			}
			model.Loaded = model.Loaded || item.Loaded || item.IsLoaded
			model.SizeBytes = max(model.SizeBytes, item.SizeBytes, item.Size)
			model.Path = configValue(item.Path, model.Path)
		}
	}
}

func bearer(key string) http.Header {
	if key == "" {
		return authHeader("")
	}
	return authHeader("Bearer " + key)
}

func (m *OMLXManager) healthy(ctx context.Context, cfg OMLXManagedConfig) bool {
	if m.healthyFn != nil {
		return m.healthyFn(ctx, cfg)
	}
	check, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	base, _ := url.Parse(omlxURL(cfg.Port))
	_, err := m.engine().models(check, base, bearer(cfg.APIKey))
	return err == nil
}

func (m *OMLXManager) Detect(ctx context.Context, baseURL, credKey string) OMLXStatus {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	status := OMLXStatus{SupportedPlatform: runtime.GOOS == "darwin" && runtime.GOARCH == "arm64"}
	status.InstallPath = m.detectInstall(m.home())
	status.Installed = status.InstallPath != ""
	status.CLIPath = cliPath(status.InstallPath)
	var configErr error
	status.ManagedConfig, configErr = m.updateConfig(nil)
	if configErr != nil {
		status.Error = configErr.Error()
	}
	status.ManagedLogPath = m.ManagedLogPath()
	status.ManagedPID = m.managedPID()
	m.fillRecoveryStatus(&status)
	system, key, _ := m.ImportSystemOMLX(ctx)
	status.SystemOMLXBaseURL = system
	status.SystemOMLXHasKey = key != ""
	engine := m.engine()
	type probe struct {
		models []OMLXModelInfo
		err    error
	}
	var pending sync.WaitGroup
	checks := map[string]*probe{}
	launch := func(base *url.URL, headers http.Header) *probe {
		id := strings.TrimRight(base.String(), "/") + "\x00" + headers.Get("Authorization")
		if existing := checks[id]; existing != nil {
			return existing
		}
		result := new(probe)
		checks[id] = result
		pending.Go(func() { result.models, result.err = engine.models(ctx, base, headers) })
		return result
	}
	if ctx.Err() != nil {
		return status
	}
	sysURL, _ := url.Parse(system)
	sysCheck := launch(sysURL, bearer(key))
	var managedCheck *probe
	if configErr == nil {
		status.ManagedBaseURL = omlxURL(status.ManagedConfig.Port)
		managedURL, _ := url.Parse(status.ManagedBaseURL)
		managedCheck = launch(managedURL, bearer(status.ManagedConfig.APIKey))
	}
	base, headers, err := engine.connection(ctx, domain.STTConfig{BaseURL: baseURL, CredentialKey: credKey})
	var target *probe
	if err == nil {
		status.BaseURL = strings.TrimRight(base.String(), "/")
		target = launch(base, headers)
	} else {
		status.Error = err.Error()
	}
	pending.Wait()
	conflict := func(err error) bool {
		var failure *speechHTTPError
		return errors.Is(err, errNotOMLX) || errors.As(err, &failure) && !errors.Is(err, domain.ErrInvalidConfig)
	}
	status.ManagedRunning = managedCheck != nil && managedCheck.err == nil
	if ctx.Err() == nil && managedCheck != nil && status.ManagedConfig.APIKey != "" {
		cached := &managedInventory{healthy: status.ManagedRunning, checked: time.Now()}
		if cached.healthy {
			cached.models = append([]OMLXModelInfo(nil), managedCheck.models...)
		}
		m.verified.Store(cached)
	}
	status.SystemOMLXDetected = sysCheck.err == nil
	status.SystemOMLXPortConflict = conflict(sysCheck.err)
	if target == nil {
		return status
	}
	if isLoopback(base) {
		status.HasLocalAPIKey = (base.Port() == sysURL.Port() && key != "") || (base.Port() == strconv.Itoa(status.ManagedConfig.Port) && status.ManagedConfig.APIKey != "")
	}
	if target.err != nil {
		status.PortConflict = conflict(target.err)
		status.NeedsAPIKey = !status.PortConflict && errors.Is(target.err, domain.ErrInvalidConfig)
		return status
	}
	status.Running = true
	status.AllModels = target.models
	status.Downloads = engine.tasks(ctx, base, headers)
	engine.enrich(ctx, base, headers, status.AllModels)
	for _, model := range status.AllModels {
		if strings.EqualFold(model.ModelType, "audio_stt") {
			status.STTModels = append(status.STTModels, model)
		}
	}
	return status
}

func (m *OMLXManager) action(ctx context.Context, baseURL, credKey, method, path, id string) error {
	engine := m.engine()
	base, headers, err := engine.connection(ctx, domain.STTConfig{BaseURL: baseURL, CredentialKey: credKey})
	if err != nil {
		return err
	}
	return engine.adminAction(ctx, base, headers, method, path, id)
}

func (e *OMLX) adminAction(ctx context.Context, base *url.URL, headers http.Header, method, path, id string) error {
	id = strings.TrimSpace(id)
	if id == "" || id == "." || id == ".." {
		return fmt.Errorf("%w: invalid oMLX identifier", domain.ErrInvalidConfig)
	}
	var body []byte
	if path == "hf/download" {
		body, _ = json.Marshal(map[string]string{"repo_id": id})
	} else {
		path = fmt.Sprintf(path, url.PathEscape(id))
	}
	var ack struct {
		Success *bool `json:"success"`
		Task    struct {
			TaskID string `json:"task_id"`
		} `json:"task"`
		Status string `json:"status"`
	}
	if err := e.admin(ctx, base, headers, method, path, body, &ack); err != nil {
		return err
	}
	if ack.Success != nil {
		if !*ack.Success {
			return errors.New("oMLX: action rejected")
		}
		return nil
	}
	if ack.Task.TaskID != "" || ack.Status == "success" || ack.Status == "ok" || (ack.Status == "unloaded" && strings.HasSuffix(path, "/unload")) {
		return nil
	}
	return errors.New("oMLX: action was not acknowledged")
}
func (m *OMLXManager) DownloadModel(ctx context.Context, baseURL, credKey, repoID string) error {
	return m.action(ctx, baseURL, credKey, http.MethodPost, "hf/download", repoID)
}
func (m *OMLXManager) CancelDownload(ctx context.Context, baseURL, credKey, taskID string) error {
	return m.action(ctx, baseURL, credKey, http.MethodPost, "hf/cancel/%s", taskID)
}
func (m *OMLXManager) RetryDownload(ctx context.Context, baseURL, credKey, taskID string) error {
	return m.action(ctx, baseURL, credKey, http.MethodPost, "hf/retry/%s", taskID)
}
func (m *OMLXManager) DeleteModel(ctx context.Context, baseURL, credKey, modelName string) error {
	return m.action(ctx, baseURL, credKey, http.MethodDelete, "hf/models/%s", modelName)
}
func (m *OMLXManager) UnloadModel(ctx context.Context, baseURL, credKey, modelID string) error {
	return m.action(ctx, baseURL, credKey, http.MethodPost, "models/%s/unload", modelID)
}

type managedInventory struct {
	checked time.Time
	healthy bool
	models  []OMLXModelInfo
}

// VerifiedOMLX only reads results of an authenticated managed-server probe.
func (m *OMLXManager) VerifiedOMLX() (bool, []OMLXModelInfo, bool) {
	cached := m.verified.Load()
	if cached == nil || time.Since(cached.checked) > time.Minute {
		return false, nil, false
	}
	return cached.healthy, append([]OMLXModelInfo(nil), cached.models...), true
}
