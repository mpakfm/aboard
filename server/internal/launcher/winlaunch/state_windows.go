package winlaunch

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/leonidas1712/aboard/server/internal/filelock"
	"github.com/leonidas1712/aboard/server/internal/privatefs"
)

var sessionName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

const handlePrefix = "wjl_"

func validHandle(handle string) bool {
	suffix, ok := strings.CutPrefix(handle, handlePrefix)
	if !ok || len(suffix) != 32 || suffix != strings.ToLower(suffix) {
		return false
	}
	_, err := hex.DecodeString(suffix)
	return err == nil
}

type record struct {
	Handle string `json:"handle"`
	PID    uint32 `json:"pid"`
	Born   uint64 `json:"born"`
}

type sessionPaths struct {
	dir    string
	guard  string
	record string
	log    string
}

func (l Launcher) sessionPaths(swarm, agent string) sessionPaths {
	dir := filepath.Join(l.Dir, "swarm-"+swarm)
	base := filepath.Join(dir, "agent-"+agent)
	return sessionPaths{dir: dir, guard: base + ".lock", record: base + ".json", log: base + ".log"}
}

// Pin the real directories while accessing the guard, metadata and output.
func lockSession(ctx context.Context, paths sessionPaths) (func(), error) {
	release, err := privatefs.PinProfile(paths.dir)
	if err != nil {
		return nil, err
	}
	guard, err := privatefs.OpenNoFollow(paths.guard, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		release()
		return nil, err
	}
	unlock := func() {
		_ = guard.Close() // Closing this handle releases its byte-range lock.
		release()
	}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		err = filelock.Lock(guard, true)
		if err == nil {
			return unlock, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			unlock()
			return nil, err
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
		}
	}
	unlock()
	return nil, ctx.Err()
}

func readRecord(path string) (record, error) {
	var rec record
	file, err := privatefs.OpenNoFollow(path, os.O_RDONLY, 0)
	if err != nil {
		return rec, err
	}
	defer func() { _ = file.Close() }()
	const maxRecord = 4096
	raw, err := io.ReadAll(io.LimitReader(file, maxRecord+1))
	if err != nil {
		return rec, err
	}
	if len(raw) > maxRecord || json.Unmarshal(raw, &rec) != nil || !validHandle(rec.Handle) || rec.PID == 0 || rec.Born == 0 {
		return record{}, errors.New("invalid Windows launcher record")
	}
	return rec, nil
}

func writeRecord(path string, rec record) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".launch-*")
	if err != nil {
		return err
	}
	name := file.Name()
	defer func() { _ = os.Remove(name) }()
	if err = json.NewEncoder(file).Encode(rec); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return fmt.Errorf("save launcher record: %w", errors.Join(err, closeErr))
	}
	return privatefs.Replace(name, path)
}
