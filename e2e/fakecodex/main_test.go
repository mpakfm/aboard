package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFixtureProcess(*testing.T) {
	if os.Getenv("ABOARD_TEST_FAKECODEX_PROCESS") == "1" {
		os.Exit(run([]string{"app-server"}))
	}
}

type fixtureReply struct {
	ID     int `json:"id"`
	Result struct {
		Data   []string `json:"data"`
		Thread struct {
			ID     string `json:"id"`
			Status struct {
				Type string `json:"type"`
			} `json:"status"`
		} `json:"thread"`
	} `json:"result"`
	Error struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func TestStrictThreads(t *testing.T) {
	const (
		loaded   = "019a0000-0000-7000-8000-000000000001"
		saved    = "019a0000-0000-7000-8000-000000000002"
		foreign  = "019a0000-0000-7000-8000-000000000003"
		unknown  = "019a0000-0000-7000-8000-000000000004"
		list     = `{"id":2,"method":"thread/loaded/list","params":{}}`
		read     = `{"id":3,"method":"thread/read","params":{"threadId":"` + saved + `"}}`
		readGone = `{"id":4,"method":"thread/read","params":{"threadId":"` + unknown + `"}}`
	)
	dir := t.TempDir()
	home, neighbor := filepath.Join(dir, "current profile"), filepath.Join(dir, "other profile")
	config, err := json.Marshal(map[string]map[string]any{
		loaded:  {"home": home},
		saved:   {"home": home, "unloaded": true},
		foreign: {"home": neighbor},
	})
	if err != nil {
		t.Fatal(err)
	}
	replies := fixtureRPC(t, home, config, list, read, readGone)
	if got := replies[2].Result.Data; len(got) != 1 || got[0] != loaded {
		t.Errorf("thread/loaded/list = %v, want [%s]", got, loaded)
	}
	if got := replies[3].Result.Thread; got.ID != saved || got.Status.Type != "notLoaded" {
		t.Errorf("saved thread/read = %+v, want %s with status notLoaded", got, saved)
	}
	if got := replies[4].Error; got.Code != -32600 || !strings.Contains(got.Message, "thread not loaded") {
		t.Errorf("unknown thread/read error = %+v, want thread not loaded", got)
	}
}

func TestStrictInvalidThreads(t *testing.T) {
	const list = `{"id":2,"method":"thread/loaded/list","params":{}}`
	const read = `{"id":3,"method":"thread/read","params":{"threadId":"019a0000-0000-7000-8000-000000000001"}}`
	replies := fixtureRPC(t, t.TempDir(), []byte(`{"019a0000-0000-7000-8000-000000000001":{"unloaded":"true"}}`), list, read)
	for _, id := range []int{2, 3} {
		if got := replies[id].Error; got.Code != -32600 || !strings.Contains(got.Message, "invalid FAKE_CODEX_THREADS") {
			t.Errorf("response %d error = %+v, want invalid FAKE_CODEX_THREADS", id, got)
		}
	}
}

func fixtureRPC(t *testing.T, home string, config []byte, requests ...string) map[int]fixtureReply {
	t.Helper()
	path := filepath.Join(t.TempDir(), "threads.json")
	if err := os.WriteFile(path, config, 0o600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestFixtureProcess$") //nolint:gosec // Runs this Go test binary.
	cmd.Env = append(cmd.Environ(),
		"ABOARD_TEST_FAKECODEX_PROCESS=1",
		"CODEX_HOME="+home,
		"FAKE_CODEX_EXPECT_HOME=",
		"FAKE_CODEX_STRICT=1",
		"FAKE_CODEX_THREADS="+path,
	)
	const init = `{"id":1,"method":"initialize","params":{"clientInfo":{"name":"fixture","version":"1"}}}`
	cmd.Stdin = strings.NewReader(init + "\n" + strings.Join(requests, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	replies := make(map[int]fixtureReply)
	for _, line := range bytes.Split(bytes.TrimSpace(out), []byte("\n")) {
		var reply fixtureReply
		if err := json.Unmarshal(line, &reply); err != nil {
			t.Fatal(err)
		}
		if reply.ID != 0 {
			replies[reply.ID] = reply
		}
	}
	if len(replies) != len(requests)+1 {
		t.Fatalf("got %d replies for %d requests including initialize", len(replies), len(requests)+1)
	}
	return replies
}
