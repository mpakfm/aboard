// Package codex is the delivery adapter for Codex. It hands bundles to a thread with
// `codex queue`, which Codex starts once the thread's current turn ends, and checks a
// thread through `codex app-server` (JSON-RPC over standard input and output) before an
// agent is bound to it, refusing sub-agent threads.
package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/leonidas1712/aboard/server/internal/delivery"
)

// Adapter runs the codex command found on the PATH.
type Adapter struct {
	// ClientVersion is sent to the app server as the client's version.
	ClientVersion string
}

var _ delivery.Adapter = (*Adapter)(nil)

// Harness returns "codex".
func (*Adapter) Harness() string { return "codex" }

// WaitsForIdle is false: Codex queues a bundle until the thread's turn ends.
func (*Adapter) WaitsForIdle() bool { return false }

// Hand queues the bundle for the thread. The message is passed as an argument, never
// through a shell. Exit status 0 means Codex took it, which confirms it.
func (a *Adapter) Hand(ctx context.Context, h delivery.Handover) (bool, error) {
	if h.Bundle == "" {
		return false, errors.New("codex queue: empty bundle")
	}
	// The bundle is one element of the argument vector.
	cmd, err := codexCommand(ctx, "queue", "--thread", h.SessionID, "--message", h.Bundle)
	if err != nil {
		return false, fmt.Errorf("codex queue: %w", err)
	}
	var stderr bytes.Buffer
	cmd.Env = sessionEnvironment(h.CodexHome)
	cmd.Stdout = io.Discard
	cmd.Stderr = &limited{buf: &stderr, max: 4096}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil && !errors.Is(err, ctx.Err()) {
			err = fmt.Errorf("%w: %w", ctx.Err(), err)
		}
		return false, queueError(stderr.String(), err)
	}
	return true, nil
}

// queueError classifies a failed queue run. Codex may quote the message in stderr.
func queueError(stderr string, err error) error {
	// Only match a diagnostic at the start. A refusal may quote arbitrary
	// text after it, including the names of other errors.
	low := strings.TrimPrefix(strings.ToLower(firstLine(stderr)), "error: ")
	low = strings.TrimPrefix(low, "failed to queue session message: ")
	low = strings.TrimPrefix(low, "thread/queue/add failed: ")
	low = strings.TrimPrefix(low, "failed to read thread: ")
	low = strings.TrimPrefix(low, "invalid thread-store request: ")
	switch {
	case strings.HasPrefix(low, "no rollout found for thread id "),
		strings.HasPrefix(low, "thread not found:"), low == "thread not found",
		low == "thread not found in codex_home",
		strings.HasPrefix(low, "no active session found matching "):
		return fmt.Errorf("codex queue: %w", delivery.ErrTargetAbsent)
	case strings.HasPrefix(low, "direct app-server input is not allowed for spawned sub-agents"),
		strings.HasPrefix(low, "direct app-server input is not allowed for unloaded spawned sub-agents"):
		return fmt.Errorf("codex queue: %w", delivery.ErrSubAgent)
	default:
		return fmt.Errorf("codex queue: %w", err)
	}
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

// limited keeps the first max bytes written to it.
type limited struct {
	buf *bytes.Buffer
	max int
}

func (l *limited) Write(p []byte) (int, error) {
	if room := l.max - l.buf.Len(); room > 0 {
		l.buf.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// Validate reads the exact thread through the app server and refuses a thread that
// doesn't exist or that a parent thread spawned, saying so in Codex's words.
func (a *Adapter) Validate(ctx context.Context, threadID string) error {
	return a.ValidateSession(ctx, threadID, "")
}

// ValidateSession checks the thread in its session's Codex home.
func (a *Adapter) ValidateSession(ctx context.Context, threadID, home string) error {
	err := a.validate(ctx, threadID, home)
	switch {
	case errors.Is(err, delivery.ErrSubAgent):
		return &delivery.SessionError{
			Err:     err,
			Message: "This Codex thread (" + threadID + ") is a sub-agent, and messages can only go to the root conversation.",
			Hint:    "Run aboard join or aboard resume in the root Codex conversation instead.",
		}
	case errors.Is(err, delivery.ErrTargetAbsent):
		return &delivery.SessionError{
			Err:     err,
			Message: "Codex has no thread " + threadID + ".",
			Hint:    "Run aboard doctor. Codex may be running with --no-daemon, or this session's CODEX_HOME may differ. Restart Codex without --no-daemon and run aboard resume in that session.",
		}
	}
	return err
}

func (a *Adapter) validate(ctx context.Context, threadID, home string) error {
	thread, err := a.readThread(ctx, threadID, home)
	if err != nil {
		return err
	}
	if thread.ParentThreadID != nil && *thread.ParentThreadID != "" {
		return fmt.Errorf("%w: parent thread present", delivery.ErrSubAgent)
	}
	// A spawned thread read from disk can have no parentThreadId; its source says
	// {"subAgent": {...}}.
	var source map[string]json.RawMessage
	if json.Unmarshal(thread.Source, &source) == nil {
		if _, ok := source["subAgent"]; ok {
			return fmt.Errorf("%w: sub-agent source", delivery.ErrSubAgent)
		}
	}
	if thread.ThreadSource != nil && *thread.ThreadSource == "subagent" {
		return fmt.Errorf("%w: thread source subagent", delivery.ErrSubAgent)
	}
	return nil
}

// thread is the part of the app server's Thread the adapter reads.
type thread struct {
	ID             string          `json:"id"`
	ParentThreadID *string         `json:"parentThreadId"`
	Source         json.RawMessage `json:"source"`
	ThreadSource   *string         `json:"threadSource"`
}

type rpcRequest struct {
	ID     *int   `json:"id,omitempty"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

type rpcMessage struct {
	ID     *json.RawMessage `json:"id"`
	Method string           `json:"method"`
	Params json.RawMessage  `json:"params"`
	Result json.RawMessage  `json:"result"`
	Error  *rpcError        `json:"error"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// readThread reads a thread through Codex's app server.
func (a *Adapter) readThread(ctx context.Context, threadID, home string) (*thread, error) {
	resp, err := a.callAppServer(ctx, home, "", "thread/read", map[string]any{"threadId": threadID, "includeTurns": false})
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		msg := strings.ToLower(resp.Error.Message)
		if strings.Contains(msg, "thread not loaded") || strings.Contains(msg, "not found") || strings.Contains(msg, "invalid thread id") {
			return nil, fmt.Errorf("codex app-server thread/read: %w (code %d)", delivery.ErrTargetAbsent, resp.Error.Code)
		}
		return nil, fmt.Errorf("codex app-server thread/read failed (code %d)", resp.Error.Code)
	}
	var result struct {
		Thread *thread `json:"thread"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil || result.Thread == nil {
		return nil, errors.New("codex app-server thread/read: unexpected answer")
	}
	if result.Thread.ID == "" || result.Thread.ID != threadID {
		return nil, errors.New("codex app-server thread/read: response thread ID does not match the request")
	}
	return result.Thread, nil
}

// callAppServer initializes the stdio connection and reads one response.
// The app server writes one JSON message per line, with notifications in between and
// without a "jsonrpc" field.
func (a *Adapter) callAppServer(ctx context.Context, home, dir, method string, params any) (*rpcMessage, error) {
	return a.runAppServer(ctx, home, dir, method, params, nil)
}

type rpcCall func(int, string, any) (*rpcMessage, error)

func (a *Adapter) runAppServer(ctx context.Context, home, dir, method string, params any, wake *queuedTurn) (*rpcMessage, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd, err := codexCommand(ctx, "app-server")
	if err != nil {
		return nil, fmt.Errorf("codex app-server: %w", err)
	}
	cmd.Env = sessionEnvironment(home)
	cmd.Dir = dir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("codex app-server: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("codex app-server: %w", err)
	}
	// Leave stderr on the null device. A descendant can keep a copy pipe open
	// after the private app-server has released the thread and exited.
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start codex app-server: %w", err)
	}
	defer func() {
		_ = stdin.Close()
		if wake != nil {
			// EOF lets Codex flush the rollout and release its writer lock.
			timer := time.AfterFunc(5*time.Second, cancel)
			defer timer.Stop()
		} else {
			cancel()
		}
		_ = cmd.Wait()
	}()

	enc := json.NewEncoder(stdin)
	lines := bufio.NewScanner(stdout)
	lines.Buffer(make([]byte, 64<<10), 16<<20)
	call := func(id int, method string, params any) (*rpcMessage, error) {
		// In particular, a binding or boot can change during thread/queue/list.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := enc.Encode(rpcRequest{ID: &id, Method: method, Params: params}); err != nil {
			return nil, fmt.Errorf("codex app-server %s: %w", method, err)
		}
		want := fmt.Sprint(id)
		for lines.Scan() {
			var m rpcMessage
			if json.Unmarshal(lines.Bytes(), &m) != nil {
				continue
			}
			if m.ID == nil || m.Method != "" {
				if wake != nil {
					if err := wake.observe(m); err != nil {
						return nil, err
					}
				}
				continue
			}
			if strings.Trim(string(*m.ID), `"`) == want {
				return &m, nil
			}
		}
		if err := lines.Err(); err != nil {
			return nil, fmt.Errorf("codex app-server %s: %w", method, err)
		}
		return nil, fmt.Errorf("codex app-server ended before answering %s", method)
	}

	version := a.ClientVersion
	if version == "" {
		version = "0"
	}
	client := map[string]any{
		"clientInfo": map[string]string{"name": "aboard", "title": "Aboard", "version": version},
	}
	if wake != nil {
		client["capabilities"] = map[string]bool{"experimentalApi": true}
	}
	init, err := call(1, "initialize", client)
	if err != nil {
		return nil, err
	}
	if init.Error != nil {
		return nil, fmt.Errorf("codex app-server initialize failed (code %d)", init.Error.Code)
	}
	if err := enc.Encode(rpcRequest{Method: "initialized"}); err != nil {
		return nil, fmt.Errorf("codex app-server initialized: %w", err)
	}
	if wake != nil {
		return nil, wake.run(call, lines)
	}
	return call(2, method, params)
}

func sessionEnvironment(home string) []string {
	if home == "" {
		personHome, _ := os.UserHomeDir()
		home = filepath.Join(personHome, ".codex")
	}
	env := make([]string, 0, len(os.Environ())+1)
	for _, value := range os.Environ() {
		if !strings.HasPrefix(value, "CODEX_HOME=") {
			env = append(env, value)
		}
	}
	return append(env, "CODEX_HOME="+home)
}

// Version returns what `codex --version` prints, such as "codex-cli 0.159.3".
func (a *Adapter) Version(ctx context.Context) (string, error) {
	cmd, err := codexCommand(ctx, "--version")
	if err != nil {
		return "", fmt.Errorf("codex --version: %w", err)
	}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("codex --version: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// HasQueue reports whether this Codex has the queue command.
func (a *Adapter) HasQueue(ctx context.Context) bool {
	cmd, err := codexCommand(ctx, "queue", "--help")
	if err != nil {
		return false
	}
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	return cmd.Run() == nil
}
