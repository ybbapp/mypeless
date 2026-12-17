package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/storage"
)

// A missing database is a valid first launch. A broken or incompatible
// database must never be silently replaced with defaults.
func (c invocation) execute(ctx context.Context, d Desktop, path string) output {
	if strings.HasPrefix(c.Name, "setup ") {
		return c.executeSetup(ctx, d)
	}
	if d.Controller != nil {
		switch c.Name {
		case "permissions", "permissions open":
			return c.permissions(ctx, d)
		case "devices":
			return c.devices(ctx, d)
		}
	}
	var store *storage.SQLiteStore
	var err error
	s := domain.DefaultSettings()
	if d.Controller == nil {
		c.source = "database"
		info, statErr := os.Stat(path)
		switch {
		case os.IsNotExist(statErr):
			c.source = "defaults"
			s.Language = c.lang
		case statErr != nil || !info.Mode().IsRegular():
			return c.fail("database")
		default:
			store, err = storage.OpenReadOnly(ctx, path)
			if err != nil {
				return c.fail("database")
			}
			defer store.Close()
			current, err := store.CurrentSchema(ctx)
			if err != nil {
				return c.fail("database")
			}
			if !current {
				return c.fail("schema_mismatch")
			}
			d.Store = store
		}
	}
	if d.Store != nil {
		s, err = d.Store.LoadSettings(ctx)
		if err != nil {
			return c.fail("database")
		}
	}
	switch c.Name {
	case "status":
		return c.status(s, d)
	case "doctor":
		return c.doctor(ctx, s, d)
	case "test":
		return c.testProvider(ctx, s, d)
	case "config show", "config get":
		return c.show(s)
	case "config set", "config reset":
		return c.edit(ctx, d, path, s)
	default:
		return c.fail("usage")
	}
}

func (c invocation) show(s settings) output {
	if c.Name == "config get" {
		f := lookup(c.args[0])
		if f == nil {
			return c.fail("unknown_field")
		}
		value := f.read(&s)
		return c.result(map[string]any{"key": f.Key, "value": value}, fmt.Sprint(value), nil)
	}
	values := map[string]any{}
	var human strings.Builder
	for _, f := range fields {
		values[f.Key] = f.read(&s)
		fmt.Fprintf(&human, "%-28s %v\n", f.Key, values[f.Key])
	}
	return c.result(values, human.String(), nil)
}

type change struct {
	Key    string `json:"key"`
	Before any    `json:"before"`
	After  any    `json:"after"`
}

func (c invocation) fieldProblem(code, key string) *problem {
	return &problem{Code: code, Field: key, Message: c.t("error."+code, key)}
}

func (c invocation) values() (map[string]string, *problem) {
	values := make(map[string]string)
	defaults := domain.DefaultSettings()
	args := c.args
	if c.Name == "config set" && len(args) == 2 && !strings.Contains(args[0], "=") && !strings.Contains(args[1], "=") {
		args = []string{args[0] + "=" + args[1]}
	}
	for _, arg := range args {
		key, value, provided := strings.Cut(arg, "=")
		if provided != (c.Name == "config set") {
			return nil, &problem{Code: "usage", Message: c.t("error.usage")}
		}
		f := lookup(key)
		if f == nil {
			return nil, &problem{Code: "unknown_field", Message: c.t("error.unknown_field")}
		}
		if f.set == nil {
			return nil, c.fieldProblem("read_only", key)
		}
		if _, ok := values[key]; ok {
			return nil, c.fieldProblem("duplicate_field", key)
		}
		if !provided {
			value = fmt.Sprint(f.read(&defaults))
		}
		values[key] = value
	}
	return values, nil
}

func (c invocation) edit(ctx context.Context, d Desktop, path string, base settings) output {
	values, issue := c.values()
	if issue != nil {
		return c.result(nil, "", issue)
	}
	var devices []domain.AudioDevice
	if id, ok := values["audioDevice"]; ok && id != "default" {
		if d.Controller == nil {
			return c.fail("desktop_required")
		}
		var err error
		devices, err = d.Controller.ListAudioDevices(ctx)
		if err != nil {
			return c.fail("devices")
		}
	}
	changes := []change{}
	apply := func(s *settings) error {
		before := *s
		for _, f := range fields {
			v, ok := values[f.Key]
			if !ok {
				continue
			}
			if f.Key == "audioDevice" && v != "default" {
				found := false
				for _, dev := range devices {
					if v == deviceRef(dev.ID) {
						s.AudioDeviceID = dev.ID
						found = true
						break
					}
				}
				if found {
					continue
				}
			}
			if !f.set(s, v) {
				issue = c.fieldProblem("invalid_value", f.Key)
				return domain.ErrInvalidConfig
			}
		}
		if key := validateEdit(s, values); key != "" {
			issue = c.fieldProblem("invalid_value", key)
			return domain.ErrInvalidConfig
		}
		for _, f := range fields {
			a, b := f.read(&before), f.read(s)
			if a != b {
				changes = append(changes, change{f.Key, a, b})
			}
		}
		return nil
	}
	var err error
	if d.Controller != nil && !c.dryRun {
		err = d.Controller.EditSettings(ctx, apply)
	} else {
		next := base
		err = apply(&next)
		if err == nil && !c.dryRun && !reflect.DeepEqual(base, next) {
			if c.source == "defaults" {
				// Only validated writes may create a DB. Prevent SQLite URI options
				// supplied through an environment override from changing the target.
				if strings.Contains(path, "?") || strings.HasPrefix(path, "file:") || path == ":memory:" {
					return c.fail("database")
				}
				var store *storage.SQLiteStore
				store, err = storage.NewSQLiteStore(path)
				if err == nil {
					err = store.SaveSettings(ctx, next)
					_ = store.Close()
					c.source = "database"
				}
			} else {
				err = storage.SaveOfflineSettings(ctx, path, base, next)
			}
		}
	}
	if issue != nil {
		return c.result(nil, "", issue)
	}
	if errors.Is(err, domain.ErrBusy) {
		return c.fail("busy")
	}
	if err != nil {
		return c.fail("save")
	}
	var human strings.Builder
	label := "saved"
	if c.dryRun {
		label = "preview"
	} else if len(changes) == 0 {
		label = "unchanged"
	}
	fmt.Fprintln(&human, c.t(label))
	for _, delta := range changes {
		fmt.Fprintf(&human, "  %s  %v → %v\n", delta.Key, delta.Before, delta.After)
	}
	return c.result(map[string]any{"dryRun": c.dryRun, "changes": changes}, human.String(), nil)
}
