package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/board"
)

func TestPushPayload(t *testing.T) {
	n := board.PushMessage{Board: "docs", ID: "msg_example", Seq: 15, Sender: "writer", Body: "  Пишу\n\t  отчёт\u202e   " + strings.Repeat("🚀", 150)}
	for _, hidden := range []bool{false, true} {
		payload, err := pushPayload(n, hidden)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if e := json.Unmarshal(payload, &got); e != nil {
			t.Fatal(e)
		}
		if got["v"] != float64(1) || got["board"] != "docs" || got["message"] != n.ID || got["seq"] != float64(n.Seq) {
			t.Fatalf("destination %v", got)
		}
		if hidden {
			if len(got) != 4 {
				t.Fatal("private preview leaked")
			}
		} else if preview, ok := got["preview"].(string); !ok || got["sender"] != "writer" || len([]rune(preview)) != 100 || !strings.HasSuffix(preview, "…") || !strings.HasPrefix(preview, "Пишу отчёт 🚀") {
			t.Fatalf("unexpected preview %q", preview)
		}
	}
	if got := pushText("  Проверено.  "); got != "Проверено." {
		t.Fatal(got)
	}
}

func TestPushPreviewBoundaries(t *testing.T) {
	family := "👨‍👩‍👧‍👦"
	for _, tc := range []struct{ input, want string }{
		{strings.Repeat("x", 100), strings.Repeat("x", 100)},
		{strings.Repeat("x", 98) + family + "yz", strings.Repeat("x", 98) + family + "…"},
		{strings.Repeat(family, 22), strings.Repeat(family, 20) + "…"},
		{"\n\t \r", ""},
	} {
		if got := pushText(tc.input); got != tc.want {
			t.Errorf("preview mismatch: %q", got)
		}
	}
}
