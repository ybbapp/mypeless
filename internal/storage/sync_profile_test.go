package storage

import (
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
)

func TestProfileOutboxAndRetry(test *testing.T) {
	ctx := test.Context()
	store, err := NewSQLiteStore(":memory:")
	checkSync(test, err)
	defer store.Close()
	files := map[string][]byte{"scenes/work.md": []byte("hello")}
	scan := func(want bool) {
		test.Helper()
		changed, err := store.SyncLocalProfile(ctx, files)
		checkSync(test, err)
		if changed != want {
			test.Fatalf("changed = %v, want %v", changed, want)
		}
	}
	scan(false)
	checkSync(test, store.Join(ctx, uuid.NewString()))
	scan(true)
	scan(false)
	seq, event, err := store.NextEvent(ctx)
	checkSync(test, err)
	if event.Kind != "profile_put" || event.Key != "scenes/work.md" || string(event.Data) != `{"content":"hello"}` {
		test.Fatal(event)
	}
	_, err = store.Receive(ctx, event.Device, seq, "local", event, true)
	checkSync(test, err)
	clear(files)
	scan(true)
	scan(false)
	_, event, err = store.NextEvent(ctx)
	checkSync(test, err)
	if event.Kind != "profile_delete" || event.Key != "scenes/work.md" {
		test.Fatal(event)
	}
	remote := Event{Kind: "profile_put", Key: event.Key, Device: uuid.NewString(), Counter: event.Counter + 1, Data: []byte(`{"content":"retry"}`)}
	apply := func(failure error) (bool, error) {
		return store.ReceiveProfile(ctx, remote.Device, 1, "remote", remote, func(rel string, data []byte, deleted bool) error {
			if rel != remote.Key || string(data) != "retry" || deleted {
				test.Fatal(rel, string(data), deleted)
			}
			return failure
		})
	}
	if changed, err := apply(os.ErrPermission); changed || !errors.Is(err, os.ErrPermission) {
		test.Fatal(changed, err)
	}
	if changed, err := apply(nil); !changed || err != nil {
		test.Fatal(changed, err)
	}
	files[remote.Key] = []byte("retry")
	scan(false)
}
