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
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/imagepicker"
)

type fileChannel interface {
	SendText(string) error
	Send([]byte) error
	BufferedAmount() uint64
}

var errFileSize = errors.New("请选择 25 MiB 以内的非空文件")

func sendFile(ctx context.Context, channel fileChannel, id, name string, data []byte) (err error) {
	if len(data) == 0 || len(data) > 25<<20 {
		return errFileSize
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	kind := mime.TypeByExtension(filepath.Ext(name))
	if kind == "" {
		kind = http.DetectContentType(data)
	}
	start, _ := json.Marshal(map[string]any{"type": "file-start", "id": id, "name": name, "mime": kind, "size": len(data), "sha256": fmt.Sprintf("%x", sha256.Sum256(data))})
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

func pickFile(ctx context.Context, photo bool) (string, []byte, error) {
	var paths []string
	var err error
	if photo {
		paths, err = imagepicker.Pick(ctx, imagepicker.Options{})
	} else {
		paths, err = mygo.Dialog.Open(mygo.OpenDialogOptions{})
	}
	if err != nil || len(paths) == 0 {
		return "", nil, err
	}
	path := paths[0]
	if runtime.GOOS == "android" || runtime.GOOS == "ios" {
		defer os.Remove(path)
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (25<<20)+1))
	return filepath.Base(path), data, err
}

func (remote *app) finishTransfer(status string) {
	if remote.stopTransfer != nil {
		remote.stopTransfer()
		remote.stopTransfer = nil
		remote.transferID = ""
		remote.status = status
	}
}

func (remote *app) transfer(photo bool) {
	if remote.peer == nil || remote.stopTransfer != nil || !remote.hasControl() {
		return
	}
	channel := remote.peer.file
	id := rand.Text()
	ctx, cancel := context.WithCancel(context.Background())
	remote.transferID, remote.stopTransfer = id, cancel
	remote.status = "正在发送…"
	remote.refresh()
	go func() {
		name, data, err := pickFile(ctx, photo)
		status := ""
		if err == nil && name != "" {
			timeout, stop := context.WithTimeout(ctx, 90*time.Second)
			defer stop()
			err = sendFile(timeout, channel, id, name, data)
			if err == nil {
				<-timeout.Done()
				err = timeout.Err()
			}
		}
		if err != nil {
			status = "发送失败，请检查连接或文件权限"
		}
		if errors.Is(err, errFileSize) {
			status = err.Error()
		}
		remote.window.Update(func() {
			if remote.transferID == id {
				remote.finishTransfer(status)
				remote.refresh()
			}
		})
	}()
}
