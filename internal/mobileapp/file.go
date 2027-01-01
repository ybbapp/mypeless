package mobileapp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/imagepicker"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const (
	maxDropFileBytes   = 25 << 20  // 25 MiB per file
	maxBatchFiles      = 9         // max 9 items per single pick/drop batch
	maxBatchTotalBytes = 100 << 20 // 100 MiB cumulative per batch
)

type fileChannel interface {
	SendText(string) error
	Send([]byte) error
	BufferedAmount() uint64
}

var (
	errFileSize       = errors.New("请选择 25 MiB 以内的非空文件")
	errFileUnreadable = errors.New("无法读取所选文件，请重试")
	errFileIsDir      = errors.New("暂不支持直接发送文件夹")
)

var (
	pickFilesFn      func(ctx context.Context, photo bool) ([]string, error)
	callPickPhotosFn = func(ctx context.Context, payload map[string]any, out any) error {
		return mygo.Native("remoteinput").Call(ctx, "pickPhotos", payload, out)
	}
	fallbackPickImagesFn = func(ctx context.Context, limit int) ([]string, error) {
		return imagepicker.Pick(ctx, imagepicker.Options{Kind: imagepicker.Images, Limit: limit})
	}
)

func pickPhotosSupported(goos string) bool {
	return goos == "ios" || goos == "android"
}

func buildPickPhotosPayload(lang domain.Language) map[string]any {
	return map[string]any{
		"limit":        maxBatchFiles,
		"allowCamera":  true,
		"cameraTitle":  i18n.T(lang, "mobile.composer.takePhoto"),
		"libraryTitle": i18n.T(lang, "mobile.composer.chooseLibrary"),
		"cancelTitle":  i18n.T(lang, "common.cancel"),
	}
}

func pickPhotosErrorMessage(lang domain.Language, err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "NoCamera"):
		return i18n.T(lang, "mobile.file.noCamera")
	case strings.Contains(msg, "CameraDenied"):
		return i18n.T(lang, "mobile.file.cameraDenied")
	case strings.Contains(msg, "PhotoLoadFailed"):
		return "无法读取所选照片，请确认照片已下载到本地后重试"
	default:
		return "发送失败，请检查连接或文件权限"
	}
}

func (remote *app) setPickingAttachment(picking bool) {
	if remote != nil {
		remote.transferState().pickingAttachment.Store(picking)
	}
}

func (remote *app) isPickingAttachment() bool {
	return remote != nil && remote.transferState().pickingAttachment.Load()
}

func (remote *app) handleHide() {
	remote.interruptShare()
	remote.releaseModifiersOnBackground()
	remote.stopLANDiscovery()
	if !remote.isPickingAttachment() {
		remote.hideWithScreen()
	}
	if remote.isBuiltinKeyboardActive() {
		remote.dismissKeyboard()
	}
}

func defaultPickFiles(ctx context.Context, photo bool) ([]string, error) {
	return defaultPickFilesWithLang(ctx, photo, domain.LanguageChinese)
}

func defaultPickFilesWithLang(ctx context.Context, photo bool, lang domain.Language) ([]string, error) {
	return pickFilesForPlatform(ctx, photo, lang, runtime.GOOS)
}

func pickFilesForPlatform(ctx context.Context, photo bool, lang domain.Language, goos string) ([]string, error) {
	if photo {
		if pickPhotosSupported(goos) {
			var r struct {
				Paths []string `json:"paths"`
			}
			if err := callPickPhotosFn(ctx, buildPickPhotosPayload(lang), &r); err == nil {
				return r.Paths, nil
			} else if !strings.Contains(err.Error(), "NoMethod") {
				return nil, err
			}
		}
		return fallbackPickImagesFn(ctx, maxBatchFiles)
	}
	return mygo.Dialog.Open(mygo.OpenDialogOptions{Multiple: true})
}

func pickFiles(ctx context.Context, photo bool) ([]string, error) {
	if pickFilesFn != nil {
		return pickFilesFn(ctx, photo)
	}
	return defaultPickFiles(ctx, photo)
}

func defaultCleanupPickedFiles() bool {
	return runtime.GOOS == "android" || runtime.GOOS == "ios"
}

func sendFile(ctx context.Context, channel fileChannel, id, name string, data []byte) (err error) {
	return sendFileFrames(ctx, channel, id, name, data, "", "", 0, 0)
}
func sendFileFrames(ctx context.Context, channel fileChannel, id, name string, data []byte, kind, batch string, index, count int) (err error) {
	if len(data) == 0 || len(data) > maxDropFileBytes {
		return errFileSize
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if kind == "" {
		kind = mime.TypeByExtension(filepath.Ext(name))
	}
	if kind == "" {
		kind = http.DetectContentType(data)
	}
	header := map[string]any{"type": "file-start", "id": id, "name": name, "mime": kind, "size": len(data), "sha256": fmt.Sprintf("%x", sha256.Sum256(data))}
	if batch != "" {
		header["purpose"] = "focus"
		header["batchId"] = batch
		header["index"] = index
		header["count"] = count
	}
	start, _ := json.Marshal(header)
	if err := channel.SendText(string(start)); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			abort, _ := json.Marshal(map[string]string{"type": "file-cancel", "id": id})
			_ = channel.SendText(string(abort))
		}
	}()
	for len(data) > 0 {
		for channel.BufferedAmount() > 512<<10 && ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case <-time.After(10 * time.Millisecond):
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		count := min(64<<10, len(data))
		if err := channel.Send(data[:count]); err != nil {
			return err
		}
		data = data[count:]
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	end, _ := json.Marshal(map[string]string{"type": "file-end", "id": id})
	return channel.SendText(string(end))
}

type droppedEntry struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	TempOwned bool   `json:"-"`
	TempRoot  string `json:"-"`
	Size      int64  `json:"-"`
}

func removeIfTemp(entry droppedEntry) {
	if !entry.TempOwned {
		return
	}
	if entry.TempRoot != "" {
		_ = os.RemoveAll(entry.TempRoot)
		return
	}
	if entry.Path == "" {
		return
	}
	if info, err := os.Stat(entry.Path); err == nil && info.IsDir() {
		_ = os.RemoveAll(entry.Path)
		return
	}
	_ = os.Remove(entry.Path)
}

func resolveLivePhotoBundleImage(dirPath string) (string, os.FileInfo, bool) {
	if !strings.EqualFold(filepath.Ext(dirPath), ".pvt") {
		return "", nil, false
	}
	items, err := os.ReadDir(dirPath)
	if err != nil {
		return "", nil, false
	}
	for _, ext := range []string{".jpg", ".jpeg", ".png", ".heic", ".heif", ".webp", ".gif"} {
		for _, item := range items {
			if item.IsDir() || !strings.EqualFold(filepath.Ext(item.Name()), ext) {
				continue
			}
			full := filepath.Join(dirPath, item.Name())
			info, err := os.Stat(full)
			if err == nil && !info.IsDir() && info.Size() > 0 {
				return full, info, true
			}
		}
	}
	return "", nil, false
}

type transferBatchState struct {
	mu                sync.Mutex
	pickingAttachment atomic.Bool
	total             int
	index             int
	sent              int
	attachedVisual    int
	failed            int
	skipped           int
	batchBytes        int64
	notice            string
	pickFn            func(ctx context.Context, photo bool) ([]string, error)
	cleanupPicked     func() bool
	channelFn         func() fileChannel
	dispatchUI        func(func())
}

var (
	transferStatesMu sync.Mutex
	transferStates   = make(map[*app]*transferBatchState)
)

func (remote *app) transferState() *transferBatchState {
	transferStatesMu.Lock()
	defer transferStatesMu.Unlock()
	st := transferStates[remote]
	if st == nil {
		st = &transferBatchState{}
		transferStates[remote] = st
	}
	return st
}

func (remote *app) transferProgress() (active bool, index, total int) {
	if remote.stopTransfer == nil {
		return false, 0, 0
	}
	st := remote.transferState()
	st.mu.Lock()
	defer st.mu.Unlock()
	return true, st.index, st.total
}

func (remote *app) activeFileChannel() fileChannel {
	st := remote.transferState()
	st.mu.Lock()
	fn := st.channelFn
	st.mu.Unlock()
	if fn != nil {
		return fn()
	}
	if remote.peer != nil && remote.peer.file != nil {
		return remote.peer.file
	}
	return nil
}

func (remote *app) dispatchTransferUI(fn func()) {
	st := remote.transferState()
	st.mu.Lock()
	custom := st.dispatchUI
	st.mu.Unlock()
	if custom != nil {
		custom(fn)
		return
	}
	if remote.window != nil {
		remote.window.Update(fn)
		return
	}
	fn()
}

func (remote *app) resetBatchCounters() {
	st := remote.transferState()
	st.mu.Lock()
	st.total = 0
	st.index = 0
	st.sent = 0
	st.attachedVisual = 0
	st.failed = 0
	st.skipped = 0
	st.batchBytes = 0
	st.notice = ""
	st.mu.Unlock()
}

func (remote *app) finishTransfer(status string) {
	remote.finishTransferWithVisual(status, false)
}

func (remote *app) finishTransferWithVisual(status string, attachedVisual bool) {
	st := remote.transferState()
	hadActive := false
	if remote.stopTransfer != nil {
		hadActive = true
		remote.stopTransfer()
		remote.stopTransfer = nil
		remote.transferID = ""
		st.mu.Lock()
		if status == "已发送到电脑" {
			st.sent++
			if attachedVisual {
				st.attachedVisual++
			}
		} else if status != "" {
			st.failed++
		}
		st.mu.Unlock()
	}

	if len(remote.dropQueue) > 0 && remote.connected && !remote.reconnecting && remote.hasControl() && remote.activeFileChannel() != nil {
		next := remote.dropQueue[0]
		remote.dropQueue = remote.dropQueue[1:]
		remote.sendBatchEntry(next)
		return
	}

	if len(remote.dropQueue) > 0 {
		remote.clearDropQueue()
	}

	if hadActive {
		st.mu.Lock()
		total := st.total
		sent := st.sent
		attached := st.attachedVisual
		failed := st.failed
		notice := st.notice
		st.mu.Unlock()

		attachedLabel := i18n.T(remote.currentLang(), "mobile.file.attachedToDictation")

		switch {
		case status == "":
			remote.status = ""
		case total > 1:
			var summary string
			switch {
			case failed == 0 && sent > 0:
				summary = fmt.Sprintf("已发送 %d 个文件到电脑", sent)
				if attached == sent {
					summary += " · " + attachedLabel
				} else if attached > 0 {
					summary += fmt.Sprintf("（%d 个%s）", attached, attachedLabel)
				}
			case sent > 0 && failed > 0:
				summary = fmt.Sprintf("已发送 %d/%d 个文件，%d 个失败", sent, total, failed)
				if attached > 0 {
					summary += fmt.Sprintf("（%d 个%s）", attached, attachedLabel)
				}
			default:
				summary = status
			}
			if notice != "" {
				summary += "（" + notice + "）"
			}
			remote.status = summary
		default:
			resolved := status
			if status == "已发送到电脑" && attached > 0 {
				resolved = attachedLabel
			}
			if notice != "" {
				remote.status = resolved + "（" + notice + "）"
			} else {
				remote.status = resolved
			}
		}
	}
	remote.resetBatchCounters()
}

func (remote *app) cancelAllTransfers() {
	remote.clearDropQueue()
	remote.finishTransfer("")
}

func (remote *app) clearDropQueue() {
	for _, item := range remote.dropQueue {
		removeIfTemp(item)
	}
	remote.dropQueue = nil
	remote.dropHover = false
	if remote.stopTransfer == nil {
		remote.resetBatchCounters()
	}
}

func validateBatchEntries(entries []droppedEntry) (accepted []droppedEntry, totalBytes int64, notice string, emptyErr string) {
	if len(entries) == 0 {
		return nil, 0, "", ""
	}
	var notes []string
	truncated := 0
	if len(entries) > maxBatchFiles {
		truncated = len(entries) - maxBatchFiles
		for _, extra := range entries[maxBatchFiles:] {
			removeIfTemp(extra)
		}
		entries = entries[:maxBatchFiles]
		notes = append(notes, fmt.Sprintf("单次最多 %d 个，仅发送前 %d 个", maxBatchFiles, maxBatchFiles))
	}

	skippedFileSize := 0
	skippedDir := 0
	skippedUnreadable := 0
	skippedBatchCap := 0
	accepted = make([]droppedEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Path == "" {
			continue
		}
		info, err := os.Stat(entry.Path)
		if err != nil {
			removeIfTemp(entry)
			skippedUnreadable++
			continue
		}
		if info.IsDir() {
			if imgPath, imgInfo, ok := resolveLivePhotoBundleImage(entry.Path); ok {
				if entry.TempOwned && entry.TempRoot == "" {
					entry.TempRoot = entry.Path
				}
				entry.Path = imgPath
				entry.Name = filepath.Base(imgPath)
				info = imgInfo
			} else {
				removeIfTemp(entry)
				skippedDir++
				continue
			}
		}
		if info.Size() <= 0 || info.Size() > maxDropFileBytes {
			removeIfTemp(entry)
			skippedFileSize++
			continue
		}
		sz := info.Size()
		if totalBytes+sz > maxBatchTotalBytes {
			removeIfTemp(entry)
			skippedBatchCap++
			continue
		}
		entry.Size = sz
		if entry.Name == "" {
			entry.Name = filepath.Base(entry.Path)
		}
		totalBytes += sz
		accepted = append(accepted, entry)
	}

	if skippedFileSize > 0 {
		notes = append(notes, fmt.Sprintf("已跳过 %d 个超过 25 MiB 或空文件", skippedFileSize))
	}
	if skippedDir > 0 {
		notes = append(notes, fmt.Sprintf("已跳过 %d 个文件夹", skippedDir))
	}
	if skippedUnreadable > 0 {
		notes = append(notes, fmt.Sprintf("已跳过 %d 个无法读取的文件", skippedUnreadable))
	}
	if skippedBatchCap > 0 {
		notes = append(notes, fmt.Sprintf("已跳过 %d 个超出 100 MiB 总量上限的文件", skippedBatchCap))
	}
	notice = strings.Join(notes, "；")

	if len(accepted) == 0 {
		switch {
		case skippedFileSize > 0 && skippedBatchCap == 0 && skippedDir == 0 && skippedUnreadable == 0:
			emptyErr = errFileSize.Error()
		case skippedUnreadable > 0 && skippedFileSize == 0 && skippedDir == 0 && skippedBatchCap == 0:
			emptyErr = errFileUnreadable.Error()
		case skippedDir > 0 && skippedFileSize == 0 && skippedUnreadable == 0 && skippedBatchCap == 0:
			emptyErr = errFileIsDir.Error()
		case skippedBatchCap > 0:
			emptyErr = "单次累计不能超过 100 MiB"
		case truncated > 0:
			emptyErr = fmt.Sprintf("单次最多 %d 个文件", maxBatchFiles)
		default:
			emptyErr = errFileSize.Error()
		}
	}
	return accepted, totalBytes, notice, emptyErr
}

func (remote *app) enqueueBatchFiles(entries []droppedEntry) {
	if !remote.connected || remote.reconnecting {
		for _, e := range entries {
			removeIfTemp(e)
		}
		remote.status = "请先连接电脑再发送文件"
		remote.refresh()
		return
	}
	if !remote.hasControl() {
		for _, e := range entries {
			removeIfTemp(e)
		}
		remote.status = "当前未持有控制权，请先点击请求控制"
		remote.refresh()
		return
	}
	if remote.activeFileChannel() == nil {
		for _, e := range entries {
			removeIfTemp(e)
		}
		remote.status = "当前连接不支持文件直传"
		remote.refresh()
		return
	}

	accepted, totalBytes, notice, emptyErr := validateBatchEntries(entries)
	if len(accepted) == 0 {
		remote.resetBatchCounters()
		if emptyErr != "" {
			remote.status = emptyErr
		}
		remote.refresh()
		return
	}

	st := remote.transferState()
	st.mu.Lock()
	st.total = len(accepted)
	st.index = 0
	st.sent = 0
	st.failed = 0
	st.skipped = len(entries) - len(accepted)
	st.batchBytes = totalBytes
	st.notice = notice
	st.mu.Unlock()

	if len(accepted) > 1 {
		remote.dropQueue = append([]droppedEntry(nil), accepted[1:]...)
	} else {
		remote.dropQueue = nil
	}
	remote.sendBatchEntry(accepted[0])
}

func (remote *app) handleDroppedFile(entry droppedEntry) {
	if entry.Path == "" {
		return
	}
	entry.TempOwned = true
	if remote.shareVisible() {
		removeIfTemp(entry)
		return
	}
	if !remote.connected || remote.reconnecting {
		_ = os.Remove(entry.Path)
		remote.status = "请先连接电脑再拖入图片或文件"
		remote.refresh()
		return
	}
	if !remote.hasControl() {
		_ = os.Remove(entry.Path)
		remote.status = "当前未持有控制权，请先点击请求控制"
		remote.refresh()
		return
	}
	if remote.activeFileChannel() == nil {
		_ = os.Remove(entry.Path)
		remote.status = "当前连接不支持文件直传"
		remote.refresh()
		return
	}
	if remote.stopTransfer != nil {
		info, err := os.Stat(entry.Path)
		if err != nil {
			removeIfTemp(entry)
			remote.status = errFileUnreadable.Error()
			remote.refresh()
			return
		}
		if info.IsDir() {
			if imgPath, imgInfo, ok := resolveLivePhotoBundleImage(entry.Path); ok {
				entry.TempRoot = entry.Path
				entry.Path = imgPath
				entry.Name = filepath.Base(imgPath)
				info = imgInfo
			} else {
				removeIfTemp(entry)
				remote.status = errFileIsDir.Error()
				remote.refresh()
				return
			}
		}
		if info.Size() <= 0 || info.Size() > maxDropFileBytes {
			removeIfTemp(entry)
			remote.status = errFileSize.Error()
			remote.refresh()
			return
		}
		st := remote.transferState()
		st.mu.Lock()
		if st.total >= maxBatchFiles || 1+len(remote.dropQueue) >= maxBatchFiles {
			st.notice = fmt.Sprintf("单次最多 %d 个，仅发送前 %d 个", maxBatchFiles, maxBatchFiles)
			st.mu.Unlock()
			_ = os.Remove(entry.Path)
			remote.refresh()
			return
		}
		if st.batchBytes+info.Size() > maxBatchTotalBytes {
			st.notice = "超出 100 MiB 总量上限，已忽略部分文件"
			st.mu.Unlock()
			_ = os.Remove(entry.Path)
			remote.refresh()
			return
		}
		entry.Size = info.Size()
		if entry.Name == "" {
			entry.Name = filepath.Base(entry.Path)
		}
		st.total++
		st.batchBytes += info.Size()
		st.mu.Unlock()
		remote.dropQueue = append(remote.dropQueue, entry)
		remote.refresh()
		return
	}
	remote.enqueueBatchFiles([]droppedEntry{entry})
}

func (remote *app) sendBatchEntry(entry droppedEntry) {
	channel := remote.activeFileChannel()
	if channel == nil {
		removeIfTemp(entry)
		remote.status = "当前连接不支持文件直传"
		remote.resetBatchCounters()
		remote.refresh()
		return
	}
	id := rand.Text()
	ctx, cancel := context.WithCancel(context.Background())
	remote.transferID, remote.stopTransfer = id, cancel

	st := remote.transferState()
	st.mu.Lock()
	st.index++
	idx := st.index
	total := st.total
	notice := st.notice
	st.mu.Unlock()

	displayName := entry.Name
	if displayName == "" {
		displayName = filepath.Base(entry.Path)
	}
	if total > 1 {
		remote.status = fmt.Sprintf("正在发送 (%d/%d) %s…", idx, total, displayName)
	} else {
		remote.status = "正在发送 " + displayName + "…"
	}
	if notice != "" && idx == 1 {
		remote.status += "（" + notice + "）"
	}
	if remote.pad.haptic != nil {
		remote.pad.haptic.Light()
	}
	remote.refresh()

	go func() {
		defer removeIfTemp(entry)
		file, err := os.Open(entry.Path)
		var data []byte
		if err == nil {
			data, err = io.ReadAll(io.LimitReader(file, maxDropFileBytes+1))
			_ = file.Close()
		}
		status := ""
		if err == nil {
			timeout, stop := context.WithTimeout(ctx, 90*time.Second)
			defer stop()
			err = sendFile(timeout, channel, id, displayName, data)
			if err == nil {
				<-timeout.Done()
				err = timeout.Err()
			}
		}
		if err != nil {
			if errors.Is(err, context.Canceled) {
				status = ""
			} else if errors.Is(err, errFileSize) {
				status = err.Error()
			} else {
				status = "发送失败，请检查连接或电脑远控权限"
			}
		}
		remote.dispatchTransferUI(func() {
			if remote.transferID == id {
				remote.finishTransfer(status)
				remote.refresh()
			}
		})
	}()
}

func (remote *app) transfer(photo bool) {
	if remote.shareVisible() {
		return
	}
	remote.closeHostMenu()
	remote.setTools("")
	if remote.activeFileChannel() == nil || remote.stopTransfer != nil || !remote.hasControl() || !remote.connected || remote.reconnecting {
		return
	}
	id := rand.Text()
	ctx, cancel := context.WithCancel(context.Background())
	remote.transferID, remote.stopTransfer = id, cancel
	remote.status = "正在选择文件…"
	remote.refresh()

	lang := remote.currentLang()
	st := remote.transferState()
	st.mu.Lock()
	pick := st.pickFn
	cleanupFn := st.cleanupPicked
	st.mu.Unlock()
	if pick == nil {
		if pickFilesFn != nil {
			pick = pickFilesFn
		} else {
			pick = func(ctx context.Context, photo bool) ([]string, error) {
				return defaultPickFilesWithLang(ctx, photo, lang)
			}
		}
	}
	if cleanupFn == nil {
		cleanupFn = defaultCleanupPickedFiles
	}
	cleanupTemp := cleanupFn()

	remote.setPickingAttachment(true)
	go func() {
		defer remote.setPickingAttachment(false)
		paths, err := pick(ctx, photo)
		entries := make([]droppedEntry, 0, len(paths))
		for _, p := range paths {
			if p == "" {
				continue
			}
			entries = append(entries, droppedEntry{
				Path:      p,
				Name:      filepath.Base(p),
				TempOwned: cleanupTemp,
			})
		}

		remote.dispatchTransferUI(func() {
			if remote.transferID != id {
				for _, e := range entries {
					removeIfTemp(e)
				}
				return
			}
			// End picking placeholder cleanly before transitioning into batch transfer (or idle).
			if remote.stopTransfer != nil {
				remote.stopTransfer()
				remote.stopTransfer = nil
			}
			remote.transferID = ""

			if err != nil {
				for _, e := range entries {
					removeIfTemp(e)
				}
				if errors.Is(err, context.Canceled) {
					remote.status = ""
				} else {
					remote.status = pickPhotosErrorMessage(lang, err)
				}
				remote.resetBatchCounters()
				remote.refresh()
				return
			}
			if len(entries) == 0 {
				remote.status = ""
				remote.resetBatchCounters()
				remote.refresh()
				return
			}
			remote.enqueueBatchFiles(entries)
		})
	}()
}
