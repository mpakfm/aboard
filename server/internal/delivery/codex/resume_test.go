package codex

import (
	"bufio"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/leonidas1712/aboard/server/internal/delivery"
)

func TestResumeOnlyOwnQueueHead(t *testing.T) {
	for _, tt := range []struct {
		head   string
		resume bool
	}{{"unrelated", false}, {"stalled", true}, {"ours", true}} {
		accepted := map[string]bool{delivery.BundleHash("ours"): true, delivery.BundleHash("stalled"): true}
		w := queuedTurn{id: chatA, accepted: accepted, startup: time.NewTimer(time.Minute)}
		t.Cleanup(func() { w.startup.Stop() })
		calls, reads := 0, 0
		call := func(_ int, method string, _ any) (*rpcMessage, error) {
			switch method {
			case "thread/queue/list":
				return &rpcMessage{Result: json.RawMessage(`{"data":[{"input":[{"type":"text","text":"` + tt.head + `"}]}]}`)}, nil
			case "thread/resume":
				calls++
				return &rpcMessage{Result: json.RawMessage(`{"thread":{"id":"` + chatA + `"}}`)}, nil
			case "thread/read":
				reads++
				if reads == 1 {
					return &rpcMessage{Result: json.RawMessage(`{"thread":{"id":"` + chatA + `","status":{"type":"active"}}}`)}, nil
				}
				return &rpcMessage{Result: json.RawMessage(`{"thread":{"id":"` + chatA + `","status":{"type":"idle"}}}`)}, nil
			default:
				t.Fatalf("unexpected method %s", method)
				return nil, nil
			}
		}
		lines := bufio.NewScanner(strings.NewReader(`{"method":"turn/completed","params":{"threadId":"other","turn":{"status":"failed"}}}
{"method":"turn/completed","params":{"threadId":"` + chatA + `","turn":{"status":"completed"}}}
{"method":"turn/started","params":{"threadId":"` + chatA + `"}}
{"method":"turn/completed","params":{"threadId":"` + chatA + `","turn":{"status":"completed"}}}`))
		if err := w.run(call, lines); err != nil || w.completed != tt.resume || (calls == 1) != tt.resume || reads != 2*calls {
			t.Fatalf("head=%s resumes=%d completed=%v err=%v", tt.head, calls, w.completed, err)
		}
	}
}

func TestResumeCompletionDuringStatusRead(t *testing.T) {
	w := queuedTurn{id: chatA, accepted: map[string]bool{delivery.BundleHash("ours"): true}, startup: time.NewTimer(time.Minute)}
	t.Cleanup(func() { w.startup.Stop() })
	completion := json.RawMessage(`{"threadId":"` + chatA + `","turn":{"status":"completed"}}`)
	reads := 0
	call := func(_ int, method string, _ any) (*rpcMessage, error) {
		switch method {
		case "thread/queue/list":
			return &rpcMessage{Result: json.RawMessage(`{"data":[{"input":[{"type":"text","text":"ours"}]}]}`)}, nil
		case "thread/resume":
			return &rpcMessage{Result: json.RawMessage(`{"thread":{"id":"` + chatA + `"}}`)}, nil
		case "thread/read":
			reads++
			if reads == 1 {
				for _, name := range []string{"turn/started", "turn/completed"} {
					if err := w.observe(rpcMessage{Method: name, Params: completion}); err != nil {
						return nil, err
					}
				}
				return &rpcMessage{Result: json.RawMessage(`{"thread":{"id":"` + chatA + `","status":{"type":"active"}}}`)}, nil
			}
			return &rpcMessage{Result: json.RawMessage(`{"thread":{"id":"` + chatA + `","status":{"type":"idle"}}}`)}, nil
		}
		t.Fatalf("unexpected method %s", method)
		return nil, nil
	}
	lines := bufio.NewScanner(strings.NewReader(`{"method":"turn/completed","params":` + string(completion) + `}`))
	if err := w.run(call, lines); err != nil || reads != 2 || !w.completed {
		t.Fatalf("lost second completion: reads=%d completed=%v err=%v", reads, w.completed, err)
	}
}

func TestResumeNeverApproves(t *testing.T) {
	id := json.RawMessage("7")
	w := queuedTurn{id: chatA}
	if err := w.observe(rpcMessage{ID: &id, Method: "item/commandExecution/requestApproval"}); err == nil {
		t.Fatal("interactive request left the writer waiting")
	}
}
