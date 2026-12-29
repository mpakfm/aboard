package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/leonidas1712/aboard/server/internal/delivery"
)

// ResumeQueued uses a private stdio server. The shared daemon used by queue
// --resume keeps the thread read-only in Desktop for a minute after the turn.
func (a *Adapter) ResumeQueued(ctx context.Context, threadID, home string, accepted map[string]bool) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	wake := &queuedTurn{id: threadID, accepted: accepted, startup: time.AfterFunc(30*time.Second, cancel)}
	defer wake.startup.Stop()
	_, err := a.runAppServer(ctx, home, "", "", nil, wake)
	return err
}

type queuedTurn struct {
	id        string
	accepted  map[string]bool
	startup   *time.Timer
	completed bool
	events    uint64
}

func (w *queuedTurn) run(call rpcCall, lines *bufio.Scanner) error {
	q, err := call(2, "thread/queue/list", map[string]string{"threadId": w.id})
	if err != nil {
		return err
	}
	var queue struct {
		Data []struct{ Input []struct{ Type, Text string } }
	}
	if q.Error != nil || json.Unmarshal(q.Result, &queue) != nil || queue.Data == nil {
		return errors.New("codex thread/queue/list failed")
	}
	// Desktop may already have consumed our bundle. Never wake unrelated input.
	if len(queue.Data) == 0 {
		return nil
	}
	input := queue.Data[0].Input
	if len(input) != 1 || input[0].Type != "text" || !w.accepted[delivery.BundleHash(input[0].Text)] {
		return nil
	}
	res, err := call(3, "thread/resume", map[string]any{"threadId": w.id, "excludeTurns": true})
	if err != nil {
		return err
	}
	if res.Error != nil {
		if strings.Contains(res.Error.Message, "already has an active writer") {
			return nil
		}
		return fmt.Errorf("codex thread/resume failed (code %d)", res.Error.Code)
	}
	var result struct{ Thread thread }
	if json.Unmarshal(res.Result, &result) != nil || result.Thread.ID != w.id {
		return errors.New("codex thread/resume: unexpected thread")
	}
	for {
		if w.completed {
			// Codex can start the next queued turn just after turn/completed.
			time.Sleep(150 * time.Millisecond)
			before := w.events
			state, err := call(4, "thread/read", map[string]any{"threadId": w.id, "includeTurns": false})
			if err != nil {
				return err
			}
			var check struct {
				Thread struct {
					ID     string
					Status struct{ Type string }
				}
			}
			if state.Error != nil || json.Unmarshal(state.Result, &check) != nil || check.Thread.ID != w.id {
				return errors.New("codex thread/read: cannot verify idle thread")
			}
			// A notification received during the RPC is newer than its snapshot.
			if w.events != before {
				continue
			}
			if check.Thread.Status.Type != "active" {
				return nil
			}
			w.completed = false
		}
		if !lines.Scan() {
			return errors.New("codex app-server ended before turn completion")
		}
		var event rpcMessage
		if json.Unmarshal(lines.Bytes(), &event) == nil {
			if err := w.observe(event); err != nil {
				return err
			}
		}
	}
}

// Notifications can arrive before the resume response. Never approve a request.
func (w *queuedTurn) observe(event rpcMessage) error {
	if event.ID != nil && event.Method != "" {
		return errors.New("codex needs interactive input")
	}
	if event.Method != "turn/started" && event.Method != "turn/completed" {
		return nil
	}
	var params struct {
		ThreadID string
		Turn     struct{ Status string }
	}
	if json.Unmarshal(event.Params, &params) != nil {
		return errors.New("codex sent an invalid turn notification")
	}
	if params.ThreadID != w.id {
		return nil
	}
	w.startup.Stop()
	w.events++
	w.completed = event.Method == "turn/completed"
	if w.completed && params.Turn.Status != "completed" {
		return errors.New("codex turn did not complete successfully")
	}
	return nil
}
