// Command fakecodex stands in for the codex CLI in tests. It records every message queued
// for a thread and answers thread lookups from a file, so tests can check delivery into
// Codex without running Codex. It speaks the protocol of codex-cli 0.159.3:
//
//   - `codex queue --thread <THREAD> --message <TEXT>` prints "Queued message … for
//     thread …." and exits 0, or prints "Error: …" to standard error and exits 1.
//   - `codex app-server` reads one JSON message per line on standard input and writes one
//     per line on standard output, without a "jsonrpc" field. Requests other than
//     initialize fail with -32600 "Not initialized" until initialize succeeds, and the
//     server sends notifications of its own in between responses.
//   - `thread/read` answers {"thread": Thread}. A sub-agent thread read from disk has
//     "parentThreadId": null and "source": {"subAgent": {"thread_spawn": {...}}}. An id
//     that isn't a UUID fails with -32600 "invalid thread id: …"; a thread that doesn't
//     exist fails with -32600 "thread not loaded: <id>".
//
// Environment:
//
//	FAKE_CODEX_LOG         file for successful deliveries as {"thread","message"} lines
//	FAKE_CODEX_CALLS       file for all queue attempts except help as {"thread"} lines
//	FAKE_CODEX_THREADS     JSON object mapping thread ids to entries. Optional fields:
//	                       parent (sub-agent), missing (absent), unloaded (saved only),
//	                       home (profile path), reply_id (override thread/read's id)
//	FAKE_CODEX_STRICT      1 requires a valid thread file, rejects unlisted or foreign
//	                       threads, and restricts queueing to loaded root threads
//	FAKE_CODEX_QUEUE_FAIL  when set, queue calls fail with exit status 1
//	FAKE_CODEX_QUEUE_ECHO  1 simulates a refusal that quotes the message on stderr
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
)

// The upgrade rehearsal selects a version with the full hook set at link
// time. Keep the older default for the queue and fallback fixtures.
var versionNumber = "0.159.3"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	switch {
	case len(args) == 1 && args[0] == "--version":
		fmt.Println("codex-cli " + versionNumber)
		return 0
	case len(args) >= 1 && args[0] == "queue":
		return queue(args[1:])
	case len(args) >= 1 && args[0] == "app-server":
		if !inExpectedHome() {
			fmt.Fprintln(os.Stderr, "Error: thread not found in CODEX_HOME")
			return 1
		}
		return appServer()
	}
	fmt.Fprintln(os.Stderr, "fakecodex: unsupported arguments")
	return 2
}

// threadInfo is one entry of FAKE_CODEX_THREADS.
type threadInfo struct {
	Parent   string  `json:"parent"`
	Missing  bool    `json:"missing"`
	Unloaded bool    `json:"unloaded"`
	Home     string  `json:"home"`
	ReplyID  *string `json:"reply_id"`
}

func threads(strict bool) (map[string]*threadInfo, error) {
	raw, err := readInRoot(os.Getenv("FAKE_CODEX_THREADS"))
	var m map[string]*threadInfo
	if !strict {
		_ = json.Unmarshal(raw, &m)
		return m, nil
	}
	if err != nil {
		return nil, errors.New("cannot read FAKE_CODEX_THREADS")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if !json.Valid(raw) || dec.Decode(&m) != nil || m == nil {
		return nil, errors.New("invalid FAKE_CODEX_THREADS")
	}
	for id, info := range m {
		if !uuidPattern.MatchString(id) || info == nil {
			return nil, errors.New("invalid thread entry in FAKE_CODEX_THREADS")
		}
	}
	return m, nil
}

func codexHome() string {
	if home := os.Getenv("CODEX_HOME"); home != "" {
		return home
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".codex")
}

func inExpectedHome() bool {
	want := os.Getenv("FAKE_CODEX_EXPECT_HOME")
	return want == "" || os.Getenv("CODEX_HOME") == want
}

func (info *threadInfo) visibleIn(home string) bool {
	return info != nil && !info.Missing && (info.Home == "" || info.Home == home)
}

var uuidPattern = regexp.MustCompile(`^(urn:uuid:)?[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// readInRoot reads a file named by the environment, opened within its own directory.
func readInRoot(path string) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.ReadFile(filepath.Base(path))
}

// appendInRoot opens a file named by the environment for appending, within its own
// directory.
func appendInRoot(path string) (*os.File, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.OpenFile(filepath.Base(path), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
}

func queue(args []string) int {
	var thread, message string
	var haveThread, haveMessage bool
	var parseError string
	for len(args) > 0 {
		flag := args[0]
		args = args[1:]
		switch flag {
		case "--help":
			fmt.Println("Queue a message for an existing session\n\nUsage: codex queue [OPTIONS] --thread <THREAD> --message <TEXT>")
			return 0
		case "--thread", "--message":
			if len(args) == 0 {
				parseError = fmt.Sprintf("a value is required for '%s <VALUE>' but none was supplied", flag)
				continue
			}
			if flag == "--thread" {
				thread, haveThread = args[0], true
			} else {
				message, haveMessage = args[0], true
			}
			args = args[1:]
		default:
			parseError = "unexpected argument"
		}
	}
	if path := os.Getenv("FAKE_CODEX_CALLS"); path != "" {
		if err := appendRecord(path, map[string]string{"thread": thread}); err != nil {
			fmt.Fprintln(os.Stderr, "Error: cannot record queue attempt:", err)
			return 1
		}
	}
	if parseError != "" {
		fmt.Fprintln(os.Stderr, "error:", parseError)
		return 2
	}
	if !inExpectedHome() {
		fmt.Fprintln(os.Stderr, "Error: thread not found in CODEX_HOME")
		return 1
	}
	if !haveThread || !haveMessage {
		fmt.Fprintln(os.Stderr, "error: the following required arguments were not provided:\n  --thread <THREAD>\n  --message <TEXT>")
		return 2
	}
	if message == "" {
		fmt.Fprintln(os.Stderr, "Error: message must not be empty")
		return 1
	}
	if os.Getenv("FAKE_CODEX_QUEUE_FAIL") != "" {
		fmt.Fprintln(os.Stderr, "Error: failed to queue session message: thread/queue/add failed: thread is busy writing its rollout (code -32603)")
		return 1
	}
	if !uuidPattern.MatchString(thread) {
		fmt.Fprintln(os.Stderr, "Error: No active session found matching the supplied ID.")
		return 1
	}
	strict := os.Getenv("FAKE_CODEX_STRICT") == "1"
	known, err := threads(strict)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		return 1
	}
	info := known[thread]
	if info != nil && info.Missing || strict && !info.visibleIn(codexHome()) {
		fmt.Fprintf(os.Stderr, "Error: failed to queue session message: thread/queue/add failed: failed to read thread: "+
			"invalid thread-store request: no rollout found for thread id %s (code -32603)\n", thread)
		return 1
	}
	if strict && info.Parent != "" {
		fmt.Fprintln(os.Stderr, "Error: direct app-server input is not allowed for spawned sub-agents")
		return 1
	}
	if strict && info.Unloaded && os.Getenv("FAKE_CODEX_RELEASE") == "" {
		fmt.Fprintln(os.Stderr, "Error: No active session found matching the supplied ID.")
		return 1
	}
	if os.Getenv("FAKE_CODEX_QUEUE_ECHO") == "1" {
		fmt.Fprintf(os.Stderr, "Error: queue refused message %q\n", message)
		return 1
	}
	if path := os.Getenv("FAKE_CODEX_LOG"); path != "" || !strict {
		if err := appendRecord(path, map[string]string{"thread": thread, "message": message}); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			return 1
		}
	}
	fmt.Printf("Queued message 019a0000-0000-7000-8000-0000000000ff for thread %s.\n", thread)
	return 0
}

func appendRecord(path string, record map[string]string) error {
	line, _ := json.Marshal(record)
	f, err := appendInRoot(path)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return errors.Join(err, f.Close())
}

// appServer answers requests, one JSON message per line, on standard input.
func appServer() int {
	in := bufio.NewScanner(os.Stdin)
	out := json.NewEncoder(os.Stdout)
	initialized := false
	var resumed string
	strict := os.Getenv("FAKE_CODEX_STRICT") == "1"
	home := codexHome()
	reply := func(id, result any) { _ = out.Encode(map[string]any{"id": id, "result": result}) }
	fail := func(id any, code int, msg string) {
		_ = out.Encode(map[string]any{"error": map[string]any{"code": code, "message": msg}, "id": id})
	}
	for in.Scan() {
		var req struct {
			ID     any             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(in.Bytes(), &req) != nil || req.ID == nil {
			continue // notifications such as "initialized"
		}
		if req.Method != "initialize" && !initialized {
			fail(req.ID, -32600, "Not initialized")
			continue
		}
		switch req.Method {
		case "initialize":
			var p struct {
				ClientInfo *struct {
					Name    string `json:"name"`
					Version string `json:"version"`
				} `json:"clientInfo"`
			}
			if json.Unmarshal(req.Params, &p) != nil || p.ClientInfo == nil {
				fail(req.ID, -32600, "Invalid request: missing field `clientInfo`")
				continue
			}
			if initialized {
				fail(req.ID, -32600, "Already initialized")
				continue
			}
			initialized = true
			family, platform := "unix", runtime.GOOS
			switch platform {
			case "darwin":
				platform = "macos"
			case "windows":
				family = "windows"
			}
			reply(req.ID, map[string]any{
				"userAgent": p.ClientInfo.Name + "/" + versionNumber, "codexHome": home,
				"platformFamily": family, "platformOs": platform,
			})
			_ = out.Encode(map[string]any{"method": "remoteControl/status/changed", "params": map[string]any{"status": "disabled"}})
		case "thread/queue/list", "thread/resume":
			var p struct{ ThreadID string }
			known, err := threads(strict)
			if json.Unmarshal(req.Params, &p) != nil || err != nil || os.Getenv("FAKE_CODEX_RELEASE") == "" ||
				!known[p.ThreadID].visibleIn(home) || !known[p.ThreadID].Unloaded {
				fail(req.ID, -32600, "invalid wake target")
				continue
			}
			if req.Method == "thread/queue/list" {
				raw, err := readInRoot(os.Getenv("FAKE_CODEX_LOG"))
				var entry struct{ Thread, Message string }
				if err != nil || json.Unmarshal(raw, &entry) != nil || entry.Thread != p.ThreadID {
					fail(req.ID, -32600, "expected one accepted message")
					continue
				}
				input := []map[string]string{{"type": "text", "text": entry.Message}}
				reply(req.ID, map[string]any{"data": []any{map[string]any{"input": input}}})
				continue
			}
			resumed = p.ThreadID
			_ = out.Encode(map[string]any{"method": "turn/started", "params": map[string]string{"threadId": resumed}})
			reply(req.ID, map[string]any{"thread": map[string]string{"id": resumed}})
			_ = out.Encode(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": resumed, "turn": map[string]string{"status": "completed"}}})
		case "thread/read":
			var p struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if !uuidPattern.MatchString(p.ThreadID) {
				fail(req.ID, -32600, "invalid thread id: invalid character: expected an optional prefix of `urn:uuid:` followed by [0-9a-fA-F-]")
				continue
			}
			known, err := threads(strict)
			if err != nil {
				fail(req.ID, -32600, err.Error())
				continue
			}
			info := known[p.ThreadID]
			if info != nil && info.Missing || strict && !info.visibleIn(home) {
				fail(req.ID, -32600, "thread not loaded: "+p.ThreadID)
				continue
			}
			id, status := p.ThreadID, "notLoaded"
			if info != nil && info.ReplyID != nil {
				id = *info.ReplyID
			}
			if strict && !info.Unloaded {
				status = "idle"
			}
			thread := map[string]any{
				"id": id, "sessionId": p.ThreadID, "parentThreadId": nil, "forkedFromId": nil,
				"source": "cli", "threadSource": nil, "agentNickname": nil, "agentRole": nil,
				"status": map[string]any{"type": status}, "cliVersion": versionNumber, "turns": []any{},
			}
			if info != nil && info.Parent != "" {
				thread["source"] = map[string]any{"subAgent": map[string]any{"thread_spawn": map[string]any{
					"parent_thread_id": info.Parent, "depth": 1, "agent_path": nil, "agent_nickname": "Aquinas", "agent_role": "explorer",
				}}}
				thread["agentNickname"], thread["agentRole"] = "Aquinas", "explorer"
			}
			reply(req.ID, map[string]any{"thread": thread})
		case "thread/loaded/list":
			if !strict {
				fail(req.ID, -32601, "method not found: "+req.Method)
				continue
			}
			known, err := threads(strict)
			if err != nil {
				fail(req.ID, -32600, err.Error())
				continue
			}
			ids := []string{}
			for id, info := range known {
				if info.visibleIn(home) && !info.Unloaded {
					ids = append(ids, id)
				}
			}
			slices.Sort(ids)
			reply(req.ID, map[string]any{"data": ids, "nextCursor": nil})
		case "hooks/list":
			var params struct {
				Cwds []string `json:"cwds"`
			}
			_ = json.Unmarshal(req.Params, &params)
			var data []map[string]any
			for _, cwd := range params.Cwds {
				var hooks []map[string]any
				for _, path := range []string{filepath.Join(os.Getenv("CODEX_HOME"), "hooks.json"), filepath.Join(cwd, ".codex", "hooks.json")} {
					raw, _ := os.ReadFile(path) // #nosec G304 G703 -- The isolated fixture supplies the home and project config paths.
					var file struct {
						Hooks map[string][]struct {
							Hooks []struct {
								Command string `json:"command"`
							} `json:"hooks"`
						} `json:"hooks"`
					}
					_ = json.Unmarshal(raw, &file)
					for _, groups := range file.Hooks {
						for _, group := range groups {
							for _, handler := range group.Hooks {
								trust := os.Getenv("FAKE_CODEX_HOOK_TRUST")
								if trust == "" {
									trust = "trusted"
								}
								hooks = append(hooks, map[string]any{"command": handler.Command, "sourcePath": path, "trustStatus": trust, "currentHash": "fixture-hash", "enabled": true})
							}
						}
					}
				}
				if os.Getenv("FAKE_CODEX_HOOK_LIST_PARTIAL") == "1" && len(hooks) > 1 {
					hooks = hooks[:1]
				}
				hooks = append(hooks, map[string]any{"command": "echo another tool", "sourcePath": filepath.Join(cwd, ".codex", "hooks.json"), "trustStatus": "modified", "currentHash": "foreign-hash", "enabled": true})
				data = append(data, map[string]any{"cwd": cwd, "hooks": hooks, "errors": []any{}, "warnings": []any{}})
			}
			reply(req.ID, map[string]any{"data": data})
		default:
			fail(req.ID, -32601, "method not found: "+req.Method)
		}
	}
	if resumed != "" {
		if err := appendRecord(os.Getenv("FAKE_CODEX_RELEASE"), map[string]string{"thread": resumed}); err != nil {
			return 1
		}
	}
	return 0
}
