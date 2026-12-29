package api_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/leonidas1712/aboard/server/internal/api"
	"github.com/leonidas1712/aboard/server/internal/board"
)

func (s *testServer) pinList(token, path string) api.PinPage {
	s.t.Helper()
	got := s.call("GET", path, token, nil, "")
	s.want(got, 200, "")
	var page api.PinPage
	_, ok := got.body["next_before"]
	if err := json.Unmarshal([]byte(got.raw), &page); err != nil || page.Items == nil || !ok {
		s.t.Fatalf("invalid pin page: %s (%v)", got.raw, err)
	}
	return page
}

func (s *testServer) checkPinReceipt(got answer) {
	s.t.Helper()
	s.want(got, 200, "")
	if len(got.body) != 1 || got.body["ok"] != true {
		s.t.Fatalf("unexpected pin receipt: %s", got.raw)
	}
}

func TestPinsListRepliesAndReplayOnlyTheReceipt(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name, writer, _ := s.pair("starter")
	room := "/v1/boards/" + name
	pins := room + "/pins"
	if got := s.pinList(writer, pins); len(got.Items) != 0 || got.NextBefore != nil {
		t.Fatal(got)
	}
	first := s.searchPost(s.owner, name, map[string]any{"body": "welcome"})
	now := s.clock.Now()
	reply := s.searchPost(s.owner, name, map[string]any{"body": strings.Repeat("ёж", 110), "reply_to": first.str("id"), "to": []string{"all"}})
	s.clock.Advance(time.Second)
	before := s.head(s.owner, name)
	change := func(method string, target answer, key string) answer {
		t.Helper()
		got := s.call(method, pins+"/"+target.str("id"), s.owner, nil, key)
		s.checkPinReceipt(got)
		return got
	}
	change("PUT", reply, "reply")
	change("PUT", first, "first")
	change("PUT", reply, "")
	if got := s.head(s.owner, name); got != before+2 {
		t.Fatalf("head=%d, want %d", got, before+2)
	}
	view := s.call("GET", room, writer, nil, "")
	page := s.pinList(writer, pins+"?limit=1")
	if len(page.Items) != 1 || page.Items[0].MessageId != first.str("id") || page.NextBefore == nil || *page.NextBefore != before+2 {
		t.Fatal(page)
	}
	tail := s.pinList(writer, fmt.Sprintf("%s?before=%d&limit=1", pins, *page.NextBefore))
	if len(tail.Items) != 1 || tail.NextBefore != nil {
		t.Fatal(tail)
	}
	item := tail.Items[0]
	if item.MessageId != reply.str("id") || float64(item.Seq) != reply.body["seq"] || !item.At.Equal(now) || item.PinnedSeq != before+1 || !item.PinnedAt.Equal(s.clock.Now()) || item.Snippet != strings.Repeat("ёж", 80) {
		t.Fatal(item)
	}
	after := s.call("GET", room, writer, nil, "")
	for _, key := range []string{"head_seq", "unread", "read_up_to"} {
		if view.body[key] != after.body[key] {
			t.Errorf("listing pins changed %s", key)
		}
	}
	s.want(s.call("DELETE", pins+"/"+reply.str("id"), s.owner, nil, "reply"), 422, "idempotency_conflict")
	change("DELETE", reply, "remove")
	change("DELETE", reply, "")
	s.restart()
	if got := change("PUT", reply, "reply"); got.header.Get("Idempotent-Replayed") != "true" {
		t.Fatal("missing replay header")
	}
	if got := s.pinList(writer, pins); len(got.Items) != 1 || got.Items[0].MessageId != first.str("id") || got.NextBefore != nil {
		t.Fatal(got)
	}
	if got := s.head(s.owner, name); got != before+3 {
		t.Fatalf("head=%d, want %d", got, before+3)
	}
	change("PUT", reply, "new-decision")
	s.clock.Advance(23 * time.Hour)
	if got := change("DELETE", reply, "remove"); got.header.Get("Idempotent-Replayed") != "true" || len(s.pinList(writer, pins).Items) != 2 {
		t.Fatal("replaying an old removal overrode a new decision")
	}
	s.clock.Advance(time.Hour)
	if got := change("DELETE", reply, "remove"); got.header.Get("Idempotent-Replayed") != "" || len(s.pinList(writer, pins).Items) != 1 {
		t.Fatal("an expired receipt suppressed a new request")
	}
}

func TestPinsEnforceCurrentMembershipAndOwnership(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	maya := s.addHuman("maya")
	sam := s.addHuman("sam")
	name := s.privateBoard(maya)
	room := "/v1/boards/" + name
	pins := room + "/pins"
	target := s.searchPost(maya, name, map[string]any{"body": "team rules"})
	path := pins + "/" + target.str("id")
	s.want(s.call("GET", pins, s.owner, nil, ""), 404, "board_not_found")
	s.want(s.call("PUT", path, s.owner, nil, ""), 404, "board_not_found")
	add := func(handle string) {
		t.Helper()
		s.want(s.call("POST", room+"/people", maya, map[string]any{"handle": handle}, ""), 201, "")
	}
	add("alex")
	add("sam")
	checkAccess := func(token string, manage bool) {
		t.Helper()
		view := s.call("GET", room, token, nil, "")
		s.want(view, 200, "")
		if view.body["supports_pins"] != true || view.body["can_manage_pins"] != manage {
			t.Fatal(view.raw)
		}
		list, err := s.client(token).ListBoardsWithResponse(t.Context(), &api.ListBoardsParams{Lifecycle: ptr(api.ListBoardsParamsLifecycle("all"))})
		mustStatus(t, list, err, 200)
		if len(list.JSON200.Boards) != 1 {
			t.Fatal("missing board")
		}
		b := list.JSON200.Boards[0]
		if b.SupportsPins == nil || !*b.SupportsPins || b.CanManagePins == nil || *b.CanManagePins != manage {
			t.Fatal("board list differs from GET")
		}
	}
	checkAccess(maya, true)
	checkAccess(sam, false)
	checkAccess(s.owner, false)
	before := s.head(maya, name)
	// The server admin is an ordinary member on this board.
	for _, token := range []string{sam, s.owner} {
		for _, method := range []string{"PUT", "DELETE"} {
			s.want(s.call(method, path, token, nil, ""), 403, "owner_required")
		}
	}
	if s.head(maya, name) != before {
		t.Fatal("a denied pin changed the record")
	}
	s.want(s.call("POST", room+"/owners", maya, map[string]any{"handle": "sam"}, ""), 200, "")
	s.checkPinReceipt(s.call("PUT", path, sam, nil, "by-sam"))
	s.want(s.call("POST", room+"/leave", sam, nil, ""), 200, "")
	s.want(s.call("PUT", path, sam, nil, "by-sam"), 404, "board_not_found")
	s.want(s.call("GET", pins+"?before=1000", sam, nil, ""), 404, "board_not_found")
	add("sam")
	checkAccess(sam, false)
	s.want(s.call("PUT", path, sam, nil, "by-sam"), 403, "owner_required")
	if len(s.pinList(sam, pins).Items) != 1 {
		t.Fatal("the owner's departure removed the pin")
	}
	s.checkPinReceipt(s.call("PUT", path, maya, nil, "archive"))
	s.want(s.call("POST", room+"/archive", maya, nil, ""), 200, "")
	checkAccess(maya, false)
	if len(s.pinList(sam, pins).Items) != 1 {
		t.Fatal("archiving hid a readable pin")
	}
	s.want(s.call("PUT", path, maya, nil, "archive"), 409, "board_archived")
	s.want(s.call("DELETE", path, maya, nil, ""), 409, "board_archived")
}

func TestPinsRejectPrivateThreadsAndFormalDecisions(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name, writer, reviewer := s.pair("starter")
	owner := s.owner
	room := "/v1/boards/" + name
	coOwner := s.addHuman("maya")
	s.want(s.call("POST", room+"/people", owner, map[string]any{"handle": "maya"}, ""), 201, "")
	s.want(s.call("POST", room+"/owners", owner, map[string]any{"handle": "maya"}, ""), 200, "")
	post := func(token string, data map[string]any) answer { return s.searchPost(token, name, data) }
	ask := post(writer, map[string]any{"body": "private choice", "ask": map[string]any{"options": []string{"yes", "no"}}})
	decision := post(owner, map[string]any{"body": "private answer", "reply_to": ask.str("id"), "answer": map[string]any{"option": 1}})
	nested := post(owner, map[string]any{"body": "private nested", "reply_to": decision.str("id")})
	question := post(owner, map[string]any{"body": "agent request", "ask": map[string]any{"options": []string{"a", "b"}}, "to": []string{"@writer"}})
	answerMsg := post(writer, map[string]any{"body": "choice", "reply_to": question.str("id"), "answer": map[string]any{"option": 2}})
	another := s.searchPost(owner, s.openBoard(owner), map[string]any{"body": "other board"})
	before := s.head(owner, name)
	for _, method := range []string{"PUT", "DELETE"} {
		change := func(token string, target answer) answer {
			return s.call(method, room+"/pins/"+target.str("id"), token, nil, "")
		}
		for _, msg := range []answer{ask, decision, nested, question, answerMsg} {
			s.want(change(owner, msg), 409, "message_not_pinnable")
		}
		for _, msg := range []answer{ask, decision, nested} {
			s.want(change(coOwner, msg), 404, "message_not_found")
			s.want(change(reviewer, msg), 404, "message_not_found")
		}
		s.want(change(owner, another), 404, "message_not_found")
	}
	if s.head(owner, name) != before || len(s.pinList(owner, room+"/pins").Items) != 0 {
		t.Fatal("an invalid target changed the record")
	}
}

func TestPinsFilterPagesEventsAndExportByOriginalAudience(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name, writer, reviewer := s.pair("recommended")
	room := "/v1/boards/" + name
	pins := room + "/pins"
	reader, err := s.client(reviewer).GetMeWithResponse(t.Context())
	mustStatus(t, reader, err, 200)
	s.want(s.call("PUT", room+"/channel", s.owner, map[string]any{"enabled": true, "publisher_id": reader.JSON200.Id}, ""), 200, "")
	first := s.searchPost(s.owner, name, map[string]any{"body": "older"})
	hidden := s.searchPost(s.owner, name, map[string]any{"body": "private-to-writer", "to": []string{"@writer"}})
	last := s.searchPost(s.owner, name, map[string]any{"body": "newer"})
	change := func(method string, m answer) {
		t.Helper()
		s.checkPinReceipt(s.call(method, pins+"/"+m.str("id"), s.owner, nil, ""))
	}
	hiddenPath := pins + "/" + hidden.str("id")
	for _, agent := range []string{writer, reviewer} {
		view := s.call("GET", room, agent, nil, "")
		s.want(view, 200, "")
		if view.body["supports_pins"] != true || view.body["can_manage_pins"] != false {
			t.Fatal(view.raw)
		}
		s.want(s.call("PUT", pins+"/"+first.str("id"), agent, nil, ""), 403, "human_token_required")
	}
	s.want(s.call("PUT", hiddenPath, reviewer, nil, ""), 404, "message_not_found")
	stream := s.openStream(s.owner)
	before := stream.head()
	change("PUT", first)
	if h := stream.head(); h.Seq != before.Seq+1 || h.BoardID != before.BoardID {
		t.Fatal(h)
	}
	change("PUT", hidden)
	if h := stream.head(); h.Seq != before.Seq+2 || h.BoardID != before.BoardID {
		t.Fatal(h)
	}
	if p := s.pinList(reviewer, pins+"?limit=1"); len(p.Items) != 1 || p.Items[0].Snippet != "older" || p.NextBefore != nil {
		t.Fatalf("hidden pin affected a final page: %+v", p)
	}
	change("PUT", last)
	page := s.pinList(reviewer, pins+"?limit=1")
	if len(page.Items) != 1 || page.Items[0].Snippet != "newer" || page.NextBefore == nil || *page.NextBefore != page.Items[0].PinnedSeq {
		t.Fatal(page)
	}
	tail := s.pinList(reviewer, fmt.Sprintf("%s?before=%d&limit=1", pins, *page.NextBefore))
	if len(tail.Items) != 1 || tail.Items[0].Snippet != "older" || tail.NextBefore != nil {
		t.Fatal(tail)
	}
	if p := s.pinList(writer, pins); len(p.Items) != 3 || p.Items[1].MessageId != hidden.str("id") {
		t.Fatal(p)
	}
	export := s.call("GET", room+"/export?format=md", reviewer, nil, "")
	s.want(export, 200, "")
	if strings.Contains(export.raw, hidden.str("id")) || strings.Contains(export.raw, "private-to-writer") || !strings.Contains(export.raw, "older") {
		t.Fatal("export included unreadable content or lost visible text")
	}
	change("DELETE", hidden)
	want := []string{"message.pinned", "message.pinned", "message.pinned", "message.unpinned"}
	for _, token := range []string{writer, reviewer} {
		log, _ := s.eventsOf(token, name)
		log = log[before.Seq:]
		if len(log) != len(want) {
			t.Fatalf("pin events = %d", len(log))
		}
		for i, e := range log {
			withheld := token == reviewer && (i == 1 || i == 3)
			if e.Type != want[i] || e.Actor.Kind != "human" || e.DataWithheld != withheld || (len(e.Data) == 0) != withheld {
				t.Fatalf("pin event %d: %+v", i, e)
			}
			if !withheld {
				target := []answer{first, hidden, last, hidden}[i]
				if string(e.Data) != fmt.Sprintf(`{"message_id":%q}`, target.str("id")) {
					t.Fatal(string(e.Data))
				}
			}
		}
	}
}

func TestPinsCheckCredentialsAndRequestBounds(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name := s.openBoard(s.owner)
	room := "/v1/boards/" + name
	outsider := s.addHuman("maya")
	pins := room + "/pins"
	view := s.call("GET", room, outsider, nil, "")
	s.want(view, 200, "")
	if view.body["supports_pins"] != nil || view.body["can_manage_pins"] != nil {
		t.Fatal("an outsider was offered pin access")
	}
	s.want(s.call("GET", pins, "", nil, ""), 401, "unauthorized")
	s.want(s.call("GET", pins, outsider, nil, ""), 403, "not_on_board")
	s.want(s.call("GET", pins, s.delegate(s.owner), nil, ""), 403, "forbidden")
	for _, q := range []string{"?before=0", "?limit=0", "?limit=51", "?before=bad"} {
		s.want(s.call("GET", pins+q, s.owner, nil, ""), 400, "invalid_request")
	}
	target := s.searchPost(s.owner, name, map[string]any{"body": "notice"})
	path := pins + "/" + target.str("id")
	browser := s.cookieBrowser(s.owner)
	if got := browser.do("PUT", path, nil); got.status != 200 || got.body["ok"] != true {
		t.Fatal(got.raw)
	}
	browser.csrf = ""
	if got := browser.do("DELETE", path, nil); got.status != 403 || got.code() != "csrf_token_invalid" {
		t.Fatal(got.raw)
	}
	if p := s.pinList(s.owner, pins+"?limit=50"); len(p.Items) != 1 {
		t.Fatal(p)
	}
}

func TestPinsSerializeTwoOwnersAndMessageDeletion(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name := s.openBoard(s.owner)
	room := "/v1/boards/" + name
	maya := s.addHuman("maya")
	s.want(s.call("POST", room+"/people", s.owner, map[string]any{"handle": "maya"}, ""), 201, "")
	s.want(s.call("POST", room+"/owners", s.owner, map[string]any{"handle": "maya"}, ""), 200, "")
	pins := room + "/pins"
	race := func(method, path, otherMethod, otherPath string) (answer, answer) {
		ready := make(chan struct{})
		done := make(chan answer, 1)
		go func() {
			defer close(done)
			<-ready
			done <- s.call(method, path, maya, nil, "")
		}()
		close(ready)
		other := s.call(otherMethod, otherPath, s.owner, nil, "")
		return <-done, other
	}
	first := s.searchPost(s.owner, name, map[string]any{"body": "notice"})
	target := pins + "/" + first.str("id")
	before := s.head(s.owner, name)
	for _, method := range []string{"PUT", "DELETE", "DELETE"} {
		a, b := race(method, target, method, target)
		s.checkPinReceipt(a)
		s.checkPinReceipt(b)
	}
	log := s.eventsAfter(s.owner, name, before)
	if len(log) != 2 || log[0]["type"] != "message.pinned" || log[1]["type"] != "message.unpinned" {
		t.Fatal(log)
	}
	for range 4 {
		msg := s.searchPost(s.owner, name, map[string]any{"body": "to delete"})
		id := msg.str("id")
		pin, del := race("PUT", pins+"/"+id, "DELETE", "/v1/messages/"+id)
		s.want(del, 200, "")
		if pin.status == 200 {
			s.checkPinReceipt(pin)
		} else {
			s.want(pin, 409, "message_not_pinnable")
		}
		if p := s.pinList(maya, pins); len(p.Items) != 0 {
			t.Fatal("a deleted message is still pinned")
		}
		if err := s.st.Read(t.Context(), func(tx board.ReadTx) error {
			b, err := tx.BoardByName(name)
			if err != nil {
				return err
			}
			present, err := tx.IsPinned(b.ID, id)
			if present {
				t.Error("a stale pin row remains after deletion")
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPinsRollbackCacheFailureAndRecovery(t *testing.T) {
	t.Parallel()
	var svc *board.Service
	s := newTestServer(t, func(o *api.Options) { svc = o.Service })
	name := s.openBoard(s.owner)
	room := "/v1/boards/" + name
	pins := room + "/pins"
	maya := s.addHuman("maya")
	s.want(s.call("POST", room+"/people", s.owner, map[string]any{"handle": "maya"}, ""), 201, "")
	s.want(s.call("POST", room+"/owners", s.owner, map[string]any{"handle": "maya"}, ""), 200, "")
	target := s.searchPost(s.owner, name, map[string]any{"body": "temporary"})
	path := pins + "/" + target.str("id")
	deleted := "/v1/messages/" + target.str("id")
	before := s.head(s.owner, name)
	db, err := sql.Open("sqlite", s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	exec := func(stmt string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	// A projection error must roll back both the append and the head.
	exec("CREATE TRIGGER refuse_pin BEFORE INSERT ON message_pins BEGIN SELECT RAISE(FAIL,'projection unavailable'); END")
	s.want(s.call("PUT", path, s.owner, nil, "retry"), 500, "internal")
	if s.head(s.owner, name) != before || len(s.pinList(maya, pins).Items) != 0 {
		t.Fatal("partial pin after rollback")
	}
	exec("DROP TRIGGER refuse_pin")
	exec("CREATE TRIGGER refuse_cache BEFORE INSERT ON idempotency BEGIN SELECT RAISE(FAIL,'cache unavailable'); END")
	s.checkPinReceipt(s.call("PUT", path, s.owner, nil, "retry"))
	exec("DROP TRIGGER refuse_cache")
	// After losing the receipt, read the current state instead of resending
	// the original owner's request over another owner's choice.
	s.checkPinReceipt(s.call("DELETE", path, maya, nil, ""))
	if s.head(maya, name) != before+2 || len(s.pinList(s.owner, pins).Items) != 0 {
		t.Fatal("recovery repeated a pin")
	}
	var n int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM idempotency WHERE key='retry'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("unexpected receipt: count=%d, err=%v", n, err)
	}
	s.checkPinReceipt(s.call("PUT", path, s.owner, nil, "remove-later"))
	exec("CREATE TRIGGER refuse_delete BEFORE INSERT ON message_deletions BEGIN SELECT RAISE(FAIL,'deletion unavailable'); END")
	person, err := svc.Authenticate(t.Context(), s.owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DeleteMessage(t.Context(), person, target.str("id")); err == nil || !strings.Contains(err.Error(), "deletion unavailable") {
		t.Fatalf("want injected failure, got %v", err)
	}
	if s.head(maya, name) != before+3 || len(s.pinList(maya, pins).Items) != 1 {
		t.Fatal("failed deletion lost a pin")
	}
	exec("DROP TRIGGER refuse_delete")
	s.want(s.call("DELETE", deleted, s.owner, nil, ""), 200, "")
	s.want(s.call("PUT", path, s.owner, nil, "remove-later"), 409, "message_not_pinnable")
	s.want(s.call("DELETE", path, s.owner, nil, ""), 409, "message_not_pinnable")
	log, _ := s.eventsOf(s.owner, name)
	if len(log) != before+4 || log[before+3].Type != "message.deleted" {
		t.Fatal("deletion must remove the pin with one event")
	}
	for _, e := range log[before : before+3] {
		if !e.DataWithheld || len(e.Data) != 0 {
			t.Fatal("a pin change exposed a deleted target")
		}
	}
	keep := s.searchPost(s.owner, name, map[string]any{"body": "keep this"})
	s.checkPinReceipt(s.call("PUT", pins+"/"+keep.str("id"), maya, nil, "keep"))
	removed := s.searchPost(s.owner, name, map[string]any{"body": "remove this"})
	s.checkPinReceipt(s.call("PUT", pins+"/"+removed.str("id"), maya, nil, ""))
	s.checkPinReceipt(s.call("DELETE", pins+"/"+removed.str("id"), s.owner, nil, ""))
	want := s.pinList(s.owner, pins)
	if len(want.Items) != 1 || want.Items[0].MessageId != keep.str("id") {
		t.Fatal(want)
	}
	exec("DELETE FROM message_pins")
	if err := s.st.Write(t.Context(), func(tx board.Tx) error {
		b, err := tx.BoardByName(name)
		if err != nil {
			return err
		}
		evs, err := tx.Events(b.ID, 0, 100)
		if err != nil {
			return err
		}
		for _, e := range evs {
			if err := board.ProjectPin(tx, e); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM message_pins").Scan(&n); err != nil || n != 1 {
		t.Fatalf("projection after replay: count=%d, err=%v", n, err)
	}
	s.restart()
	if got := s.pinList(s.owner, pins); len(got.Items) != 1 || got.Items[0] != want.Items[0] {
		t.Fatal(got)
	}
}

func TestPinsRecheckAudienceWhenVisibilityChanges(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name, writer, reviewer := s.pair("starter")
	room := "/v1/boards/" + name
	pins := room + "/pins"
	msg := s.searchPost(s.owner, name, map[string]any{"body": "for the writer", "to": []string{"@writer"}})
	target := pins + "/" + msg.str("id")
	s.checkPinReceipt(s.call("PUT", target, s.owner, nil, ""))
	check := func(token string, visible bool) {
		t.Helper()
		current := s.pinList(token, pins)
		want := 0
		if visible {
			want = 1
		}
		if len(current.Items) != want || current.NextBefore != nil {
			t.Fatal(current)
		}
		evs, _ := s.eventsOf(token, name)
		for _, e := range evs {
			if e.Type == "message.pinned" {
				if e.DataWithheld == visible || strings.Contains(string(e.Data), msg.str("id")) != visible {
					t.Fatalf("visibility did not follow access to the original message: %+v", e)
				}
				return
			}
		}
		t.Fatal("missing pin event")
	}
	check(reviewer, true)
	s.want(s.call("DELETE", target, reviewer, nil, "denied"), 403, "human_token_required")
	policy := func(preset string) {
		t.Helper()
		s.want(s.call("PATCH", room, s.owner, map[string]any{"policy": map[string]any{"preset": preset}}, ""), 200, "")
	}
	policy("recommended")
	check(writer, true)
	check(reviewer, false)
	s.want(s.call("DELETE", target, reviewer, nil, "denied"), 404, "message_not_found")
	policy("starter")
	check(reviewer, true)
}
