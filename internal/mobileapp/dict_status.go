package mobileapp

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const dictStatusRPCTimeout = 8 * time.Second

// imeDictStatus mirrors the native bridge JSON schema for imeDictStatus / imeDictSyncNow.
type imeDictStatus struct {
	Tier              string   `json:"tier"`
	Version           string   `json:"version"`
	WordCountEstimate int      `json:"wordCountEstimate"`
	LMInstalled       bool     `json:"lmInstalled"`
	LMVersion         string   `json:"lmVersion"`
	PersonalCount     int      `json:"personalCount"`
	DomainCount       int      `json:"domainCount"`
	DomainNames       []string `json:"domainNames"`
	Syncing           bool     `json:"syncing"`
	LastSyncAt        int64    `json:"lastSyncAt"`
	LastSyncSource    string   `json:"lastSyncSource"`
	LastError         string   `json:"lastError"`
}

func normalizeDictStatus(st imeDictStatus) imeDictStatus {
	st.Tier = strings.TrimSpace(st.Tier)
	st.Version = strings.TrimSpace(st.Version)
	st.LMVersion = strings.TrimSpace(st.LMVersion)
	st.LastSyncSource = strings.TrimSpace(st.LastSyncSource)
	st.LastError = strings.TrimSpace(st.LastError)
	if st.WordCountEstimate < 0 {
		st.WordCountEstimate = 0
	}
	if st.PersonalCount < 0 {
		st.PersonalCount = 0
	}
	if st.DomainCount < 0 {
		st.DomainCount = 0
	}
	if len(st.DomainNames) > 0 {
		st.DomainNames = slices.Clone(st.DomainNames)
		if st.DomainCount < len(st.DomainNames) {
			st.DomainCount = len(st.DomainNames)
		}
	}
	if st.LastSyncAt < 0 {
		st.LastSyncAt = 0
	}
	return st
}

func (remote *app) applyDictStatus(st imeDictStatus) {
	remote.dictStatus = normalizeDictStatus(st)
	remote.refresh()
}

func (remote *app) handleDictStatusEvent(raw []byte) {
	var st imeDictStatus
	if json.Unmarshal(raw, &st) != nil {
		return
	}
	remote.applyDictStatus(st)
}

func (remote *app) refreshDictStatus() {
	if remote.dictStatusFn != nil {
		fn := remote.dictStatusFn
		if remote.window == nil {
			if st, err := fn(context.Background()); err == nil {
				remote.applyDictStatus(st)
			}
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), dictStatusRPCTimeout)
			defer cancel()
			if st, err := fn(ctx); err == nil {
				remote.window.Update(func() {
					remote.applyDictStatus(st)
				})
			}
		}()
		return
	}
	if remote.window == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), dictStatusRPCTimeout)
		defer cancel()
		var st imeDictStatus
		if mygo.Native("remoteinput").Call(ctx, "imeDictStatus", map[string]any{}, &st) == nil {
			remote.window.Update(func() {
				remote.applyDictStatus(st)
			})
		}
	}()
}

func (remote *app) isDictSyncing() bool {
	return remote.dictStatus.Syncing || remote.packStatus == "syncing" || remote.packStatus == "waiting"
}

func (remote *app) syncDictNow() {
	if remote.isDictSyncing() {
		return
	}
	remote.dictStatus.Syncing = true
	remote.dictStatus.LastError = ""
	remote.refresh()

	if remote.peer != nil && remote.peer.pack != nil && remote.hasControl() {
		remote.packRefresh(true)
	}

	args := map[string]any{
		"allowCloudFallback": true,
		"force":              true,
	}
	if remote.dictSyncNowFn != nil {
		fn := remote.dictSyncNowFn
		if remote.window == nil {
			st, err := fn(context.Background(), args)
			if err != nil {
				remote.dictStatus.Syncing = false
				remote.dictStatus.LastError = "failed"
				remote.refresh()
				return
			}
			remote.applyDictStatus(st)
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), dictStatusRPCTimeout)
			defer cancel()
			st, err := fn(ctx, args)
			remote.window.Update(func() {
				if err != nil {
					remote.dictStatus.Syncing = false
					remote.dictStatus.LastError = "failed"
					remote.refresh()
					return
				}
				remote.applyDictStatus(st)
			})
		}()
		return
	}
	if remote.window == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), dictStatusRPCTimeout)
		defer cancel()
		var st imeDictStatus
		err := mygo.Native("remoteinput").Call(ctx, "imeDictSyncNow", args, &st)
		remote.window.Update(func() {
			if err != nil {
				remote.dictStatus.Syncing = false
				remote.dictStatus.LastError = "failed"
				remote.refresh()
				return
			}
			remote.applyDictStatus(st)
		})
	}()
}

func (remote *app) setAICandidateEnabled(enabled bool) {
	remote.prefs.AICandidateEnabled = enabled
	if remote.pad.haptic != nil {
		remote.pad.haptic.Selection()
	}
	remote.syncIMEPrefs()
	remote.savePreferences()
}

func isChineseLocale(lang domain.Language) bool {
	base, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(string(lang), "_", "-")), "-")
	return base == "zh"
}

func formatDictWordCount(lang domain.Language, count int) string {
	if count <= 0 {
		return ""
	}
	if isChineseLocale(lang) {
		if count >= 10000 {
			wan := (count + 5000) / 10000
			return i18n.T(lang, "mobile.dict.wordsApproxK", wan)
		}
		return i18n.T(lang, "mobile.dict.wordsExact", count)
	}
	if count >= 1000 {
		k := (count + 500) / 1000
		return i18n.T(lang, "mobile.dict.wordsApproxK", k)
	}
	return i18n.T(lang, "mobile.dict.wordsExact", count)
}

func formatDictRelativeTime(lang domain.Language, now time.Time, unixMillis int64) string {
	if unixMillis <= 0 {
		return ""
	}
	delta := now.Sub(time.UnixMilli(unixMillis))
	if delta < time.Minute {
		return i18n.T(lang, "mobile.dict.timeJustNow")
	}
	if delta < time.Hour {
		return i18n.T(lang, "mobile.dict.timeMinutesAgo", int(delta/time.Minute))
	}
	if delta < 24*time.Hour {
		return i18n.T(lang, "mobile.dict.timeHoursAgo", int(delta/time.Hour))
	}
	return i18n.T(lang, "mobile.dict.timeDaysAgo", int(delta/(24*time.Hour)))
}

func dictTierPill(lang domain.Language, st imeDictStatus, syncing bool, th remoteTheme) (text string, fg, bg, border s.Color) {
	switch {
	case syncing:
		return i18n.T(lang, "mobile.dict.tier.syncing"), th.AccentText, th.AccentSoft, th.Accent.Alpha(0.28)
	case st.Tier == "full" && st.LMInstalled:
		return i18n.T(lang, "mobile.dict.tier.fullLm"), th.SuccessText, th.SuccessSoft, th.Success.Alpha(0.32)
	case st.Tier == "full":
		return i18n.T(lang, "mobile.dict.tier.full"), th.SuccessText, th.SuccessSoft, th.Success.Alpha(0.32)
	default:
		return i18n.T(lang, "mobile.dict.tier.seed"), th.WarningText, th.WarningSoft, th.Warning.Alpha(0.32)
	}
}

func dictSummaryLine(lang domain.Language, st imeDictStatus) string {
	parts := make([]string, 0, 4)
	if words := formatDictWordCount(lang, st.WordCountEstimate); words != "" {
		parts = append(parts, words)
	}
	if st.PersonalCount > 0 {
		parts = append(parts, i18n.T(lang, "mobile.dict.personalCount", st.PersonalCount))
	}
	domains := max(st.DomainCount, len(st.DomainNames))
	if domains > 0 {
		parts = append(parts, i18n.T(lang, "mobile.dict.domainCount", domains))
	}
	if st.Tier != "full" && st.PersonalCount == 0 && domains == 0 {
		parts = append(parts, i18n.T(lang, "mobile.dict.seedHint"))
	}
	return strings.Join(parts, " · ")
}

func dictErrorMessage(lang domain.Language, code string) (text, tone string) {
	switch strings.TrimSpace(code) {
	case "":
		return "", ""
	case "offline":
		return i18n.T(lang, "mobile.dict.err.offline"), "warning"
	case "metered":
		return i18n.T(lang, "mobile.dict.err.metered"), "warning"
	case "server_unavailable":
		return i18n.T(lang, "mobile.dict.err.serverUnavailable"), "warning"
	case "timeout":
		return i18n.T(lang, "mobile.dict.err.timeout"), "danger"
	case "verify_failed", "failed":
		return i18n.T(lang, "mobile.dict.err.failed"), "danger"
	default:
		return i18n.T(lang, "mobile.dict.err.failed"), "danger"
	}
}

func dictHintLine(lang domain.Language, st imeDictStatus, packStatus string, now time.Time) (text, tone string) {
	if st.Syncing || packStatus == "syncing" || packStatus == "waiting" {
		return "", ""
	}
	if st.LastError != "" {
		return dictErrorMessage(lang, st.LastError)
	}
	switch packStatus {
	case "denied", "update", "unavailable", "failed":
		return imePackStatusMessage(packStatus)
	}
	if st.LastSyncAt > 0 {
		rel := formatDictRelativeTime(lang, now, st.LastSyncAt)
		switch st.LastSyncSource {
		case "lan":
			return i18n.T(lang, "mobile.dict.syncedLan", rel), "muted"
		case "cloud":
			return i18n.T(lang, "mobile.dict.syncedCloud", rel), "muted"
		}
	}
	domains := max(st.DomainCount, len(st.DomainNames))
	if st.Tier != "full" && (st.PersonalCount > 0 || domains > 0) {
		return i18n.T(lang, "mobile.dict.seedHint"), "muted"
	}
	if packStatus == "synced" {
		return imePackStatusMessage("synced")
	}
	return "", ""
}

func (remote *app) pinyinDictionaryCard(th remoteTheme, ctrlBg s.Color) {
	lang := mobileLocale(ui.Current())
	st := normalizeDictStatus(remote.dictStatus)
	syncing := remote.isDictSyncing()
	now := time.Now()
	if remote.now != nil {
		now = remote.now()
	}

	ui.Column().Style(
		s.Width(s.Fill), s.Padding(10, 14), s.Gap(6),
		s.Background(th.Surface),
		s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
		s.Radius(radiusCard), s.NoShrink(true),
	).Children(func() {
		pillText, pillFg, pillBg, pillBorder := dictTierPill(lang, st, syncing, th)
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
			ui.Text(i18n.T(lang, "mobile.dict.title")).Style(s.FontSize(15.5), s.FontWeight(s.Bold), s.TextColor(th.Text))
			ui.Box().Style(
				s.Padding(2, 9), s.Background(pillBg),
				s.BorderWidth(1), s.BorderColor(pillBorder),
				s.Radius(radiusPill), s.NoShrink(true),
			).Children(func() {
				ui.Text(pillText).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(pillFg), s.MaxLines(1))
			})
		})

		if summary := dictSummaryLine(lang, st); summary != "" {
			ui.Text(summary).Style(s.FontSize(12.5), s.TextColor(th.TextMuted), s.LineHeight(1.3))
		}

		if hintText, hintTone := dictHintLine(lang, st, remote.packStatus, now); hintText != "" {
			hintFg := th.TextMuted
			switch hintTone {
			case "warning":
				hintFg = th.WarningText
			case "danger":
				hintFg = th.DangerText
			case "success":
				hintFg = th.SuccessText
			}
			ui.Text(hintText).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(hintFg), s.LineHeight(1.25))
		}

		showClear := st.PersonalCount > 0 || remote.packStatus != ""
		syncLabel := i18n.T(lang, "mobile.dict.syncNow")
		if syncing {
			syncLabel = i18n.T(lang, "mobile.dict.syncingBtn")
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			button(syncLabel, remote.syncDictNow).Disabled(syncing).Style(
				s.Height(36), s.NoShrink(true), s.Radius(radiusControl), s.FontSize(13),
				s.Background(th.AccentSoft), s.BorderColor(th.Accent.Alpha(0.32)), s.TextColor(th.AccentText),
			)
			if showClear {
				button(i18n.T(lang, "mobile.dict.clearPersonal"), func() {
					remote.packJob(packJob{op: "remove"})
				}).Style(
					s.Height(36), s.NoShrink(true), s.Radius(radiusControl), s.FontSize(13),
					s.Background(ctrlBg), s.BorderColor(th.BorderSubtle), s.TextColor(th.DangerText),
				)
			}
		})

		ui.Box().Style(
			s.Width(s.Fill), s.Height(1),
			s.Background(th.BorderSubtle), s.NoShrink(true),
		)

		aiStateKey := "screen.toggle.off"
		if remote.prefs.AICandidateEnabled {
			aiStateKey = "screen.toggle.on"
		}
		aiLabel := i18n.T(lang, "mobile.dict.aiCand.toggle") + " · " + i18n.T(lang, aiStateKey)
		ui.Column().Style(s.Width(s.Fill), s.Gap(3), s.NoShrink(true)).Children(func() {
			row(func() {
				btn := button(aiLabel, func() {
					remote.setAICandidateEnabled(!remote.prefs.AICandidateEnabled)
				}).Style(
					s.Height(32), s.FontSize(12.5), s.Radius(radiusControl), s.NoShrink(true),
					s.Background(ctrlBg), s.BorderColor(th.BorderSubtle), s.TextColor(th.Text),
				)
				if remote.prefs.AICandidateEnabled {
					btn.Style(s.Background(th.AccentSoft), s.BorderColor(th.Accent.Alpha(0.32)), s.TextColor(th.AccentText))
				}
			})
			ui.Text(i18n.T(lang, "mobile.dict.aiCand.hint")).Style(s.FontSize(11), s.TextColor(th.TextMuted), s.LineHeight(1.25))
		})
	})
}
