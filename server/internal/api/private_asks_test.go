package api_test

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/leonidas1712/aboard/server/internal/api"
)

const pendingOwner = "Ожидает согласования владельца"

func TestPrivateHumanAsk(t *testing.T) {
	for _, preset := range []string{"starter", "recommended"} {
		for _, visibility := range []string{"open", "private"} {
			t.Run(preset+"/"+visibility, func(t *testing.T) {
				t.Parallel()
				s := newTestServer(t)
				created := s.call("POST", "/v1/boards", s.owner, map[string]any{"template": "general", "visibility": visibility, "preset": preset}, "")
				s.want(created, 201, "")
				name := created.str("name")
				path := "/v1/boards/" + name
				other := s.addHuman("maya")
				s.want(s.call("POST", path+"/people", s.owner, map[string]any{"handle": "maya"}, ""), 201, "")
				author := s.agentOf(other, name)
				sibling := s.agentOf(other, name)
				peer := s.agentOf(s.owner, name)
				outsiders := map[string]string{"asker's person": other, "sibling": sibling.token, "addressee's agent": peer.token}
				post := func(key string, data map[string]any) answer { return s.call("POST", path+"/messages", key, data, "") }
				get := func(key, url string) answer {
					r := s.call("GET", url, key, nil, "")
					s.want(r, 200, "")
					return r
				}
				ask := post(author.token, map[string]any{"to": []string{"@alex"}, "body": "PRIVATE-question @" + peer.name + " @maya", "ask": map[string]any{"options": []string{"PRIVATE-yes", "PRIVATE-no"}}})
				s.want(ask, 201, "")
				id := ask.str("id")
				if strings.Contains(ask.raw, "PRIVATE-") || strings.Contains(get(author.token, "/v1/asks").raw, "PRIVATE-") {
					t.Error("requester received the full question")
				}
				if !strings.Contains(get(s.owner, path+"/messages").raw, "PRIVATE-question") {
					t.Fatal("missing recipient question")
				}
				check := func(waiting bool) {
					t.Helper()
					for who, key := range outsiders {
						for _, url := range []string{path + "/messages", path + "/events", path + "/threads", path + "/export", "/v1/asks?state=all"} {
							r := get(key, url)
							if strings.Contains(r.raw, "PRIVATE-") {
								t.Errorf("%s sees private content in %s", who, url)
							}
							if url == path+"/messages" && strings.Contains(r.raw, pendingOwner) != waiting {
								t.Errorf("%s: wrong pending state, want %t", who, waiting)
							}
						}
						for _, url := range []string{"/v1/messages/" + id + "/replies", fmt.Sprintf("%s/messages/%v/receipts", path, ask.body["seq"])} {
							if r := s.call("GET", url, key, nil, ""); r.status != 404 {
								t.Errorf("%s: %s returned %d", who, url, r.status)
							}
						}
						if key != other && strings.Contains(get(key, "/v1/me/inbox").raw, "PRIVATE-") {
							t.Errorf("%s sees private inbox content", who)
						}
					}
				}
				check(true)
				s.want(s.call("PUT", "/v1/messages/"+id+"/read", other, nil, ""), 404, "message_not_found")
				s.want(s.call("PUT", "/v1/messages/"+id+"/read", s.owner, nil, ""), 200, "")
				if waiting := jsonAt(get(s.owner, path).body, "asks_to_me", "blocking"); waiting != float64(1) {
					t.Fatalf("reading a question must leave it waiting: %v", waiting)
				}
				s.want(s.call("PUT", "/v1/messages/"+id+"/reactions/check", other, nil, ""), 404, "message_not_found")
				s.want(s.call("PUT", "/v1/messages/"+id+"/reactions/check", s.owner, nil, ""), 200, "")
				s.want(post(author.token, map[string]any{"reply_to": id, "body": "PRIVATE-self", "answer": map[string]any{"option": 1}}), 403, "not_asked")
				if r := post(other, map[string]any{"reply_to": id, "body": "PRIVATE-forged", "answer": map[string]any{"option": 1}}); r.status != 404 {
					t.Errorf("asker's person answering: %d", r.status)
				}
				reply := post(s.owner, map[string]any{"reply_to": id, "body": "PRIVATE-comment @" + peer.name, "answer": map[string]any{"option": 2}})
				s.want(reply, 201, "")
				nested := post(s.owner, map[string]any{"reply_to": reply.str("id"), "to": []string{"all"}, "body": "PRIVATE-nested", "expects_reply": true})
				s.want(nested, 201, "")
				s.want(post(other, map[string]any{"reply_to": nested.str("id"), "to": []string{"all"}, "body": "reply"}), 404, "message_not_found")
				check(false)
				for _, url := range []string{path + "/messages", path + "/events", path + "/threads", "/v1/asks?state=all", "/v1/me/inbox", "/v1/messages/" + id + "/replies", path + "/export"} {
					r := get(author.token, url)
					for _, secret := range []string{"PRIVATE-question", "PRIVATE-yes", "PRIVATE-comment", "PRIVATE-nested", pendingOwner} {
						if strings.Contains(r.raw, secret) {
							t.Errorf("requester saw %s in %s", secret, url)
						}
					}
				}
				result := get(author.token, "/v1/me/inbox")
				if !strings.Contains(result.raw, "PRIVATE-no") || !strings.Contains(result.raw, `"option":2`) {
					t.Error("missing refusal")
				}
			})
		}
	}
}

func TestPrivateAskWithdrawalAndFreeTextSurviveReconnect(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name, author, sibling := s.pair("starter")
	path := "/v1/boards/" + name
	watcher := s.addHuman("maya")
	s.want(s.call("POST", path+"/people", s.owner, map[string]any{"handle": "maya"}, ""), 201, "")
	stream := s.openStream(watcher)
	stream.head()
	post := func(token, key string, body map[string]any) answer {
		r := s.call("POST", path+"/messages", token, body, key)
		s.want(r, 201, "")
		return r
	}
	read := func(token, url string) string {
		r := s.call("GET", url, token, nil, "")
		s.want(r, 200, "")
		return r.raw
	}
	question := map[string]any{"body": "PRIVATE-default", "ask": map[string]any{"going_with": "PRIVATE-plan", "going_at": s.clock.Now().Add(time.Hour)}}
	ask := post(author, "private-request", question)
	if head := stream.next(); !strings.HasPrefix(head, "event: head") || strings.Contains(head, "PRIVATE-") {
		t.Fatal("stream included private content")
	}
	if !strings.Contains(read(watcher, path+"/messages"), pendingOwner) {
		t.Fatal("missing waiting status")
	}
	stream.cancel()
	post(author, "withdraw", map[string]any{"reply_to": ask.str("id"), "body": "PRIVATE-why", "answer": map[string]any{"withdrawn": true}})
	s.want(s.call("POST", path+"/messages", s.owner, map[string]any{"reply_to": ask.str("id"), "body": "too late"}, ""), 409, "ask_closed")
	if replay := post(author, "private-request", question); replay.str("id") != ask.str("id") || strings.Contains(replay.raw, pendingOwner) || strings.Contains(replay.raw, "PRIVATE-") {
		t.Fatal("replay created a new ask")
	}
	normal := post(s.owner, "", map[string]any{"body": "Ordinary board post"})
	next := post(author, "", map[string]any{"body": "PRIVATE-freetext", "ask": map[string]any{}})
	data := map[string]any{"reply_to": next.str("id"), "body": "PRIVATE-denied", "to": []string{"all"}}
	written := post(s.owner, "answer-once", data)
	s.restart()
	if post(s.owner, "answer-once", data).str("id") != written.str("id") {
		t.Fatal("answer replayed twice")
	}
	for range 2 {
		for _, token := range []string{watcher, sibling} {
			for _, url := range []string{path + "/messages?limit=1", path + "/events", path + "/export", "/v1/asks?state=all"} {
				page := read(token, url)
				if strings.Contains(page, "PRIVATE-") || strings.Contains(page, pendingOwner) {
					t.Fatalf("private content or stale status at %s", url)
				}
				if strings.HasSuffix(url, "limit=1") && !strings.Contains(page, normal.str("id")) {
					t.Fatal("hidden rows consumed the page")
				}
			}
		}
		if got := read(author, "/v1/me/inbox"); strings.Count(got, "PRIVATE-denied") != 1 || strings.Contains(got, "PRIVATE-plan") {
			t.Fatal("written refusal missing or duplicated")
		}
	}
	if !strings.Contains(read(s.owner, path+"/events"), "PRIVATE-why") {
		t.Fatal("missing withdrawal in addressee's record")
	}
}

func TestPrivateAskDefaultExpiresWithoutAnEvent(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name, author, sibling := s.pair("recommended")
	path := "/v1/boards/" + name
	watcher := s.addHuman("maya")
	s.want(s.call("POST", path+"/people", s.owner, map[string]any{"handle": "maya"}, ""), 201, "")
	q := map[string]any{"body": "PRIVATE-question", "ask": map[string]any{"going_with": "PRIVATE-choice", "going_at": s.clock.Now().Add(time.Minute)}}
	post := func() answer {
		r := s.call("POST", path+"/messages", author, q, "default")
		s.want(r, 201, "")
		return r
	}
	read := func(token, url string) string {
		r := s.call("GET", url, token, nil, "")
		s.want(r, 200, "")
		return r.raw
	}
	ask := post()
	if strings.Contains(ask.raw, "PRIVATE-") {
		t.Fatal("pending receipt includes private input")
	}
	list := "/v1/asks?state=went_with"
	if !strings.Contains(read(sibling, path+"/messages"), pendingOwner) {
		t.Fatal("missing initial status")
	}
	s.clock.Advance(time.Minute)
	s.restart()
	for _, token := range []string{sibling, watcher} {
		for _, url := range []string{path + "/messages", path + "/events", path + "/export", list} {
			r := read(token, url)
			if strings.Contains(r, "PRIVATE-") || strings.Contains(r, pendingOwner) {
				t.Fatalf("private content or stale status at %s", url)
			}
		}
	}
	for _, r := range []string{read(author, list+"&from_me=true"), read(author, path+"/messages"), post().raw} {
		if !strings.Contains(r, "PRIVATE-choice") || !strings.Contains(r, "went_with") || strings.Contains(r, "PRIVATE-question") || strings.Contains(r, pendingOwner) {
			t.Fatal("asking seat cannot recover just its own elapsed default")
		}
	}
	if strings.Contains(read(author, path+"/events"), "PRIVATE-") || strings.Contains(read(author, "/v1/me/inbox"), "PRIVATE-") {
		t.Fatal("elapsed default appeared as an event or an incoming decision")
	}
	s.want(s.call("POST", path+"/messages", s.owner, map[string]any{"reply_to": ask.str("id"), "body": "Stop"}, ""), 201, "")
	if r := read(author, path+"/messages"); strings.Contains(r, "PRIVATE-") || !strings.Contains(r, "Stop") || strings.Contains(r, "went_with") {
		t.Fatal("the person's later decision did not replace the default")
	}
}

// A pre-upgrade server saved raw ask receipts and accepted answers addressed
// to the whole board. Recreate those read models without touching any event.
func TestPrivateLegacyAskAndCachedReaction(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name, author, other := s.pair("starter")
	path := "/v1/boards/" + name
	body := map[string]any{"body": "PRIVATE-legacy", "ask": map[string]any{"options": []string{"PRIVATE-yes", "PRIVATE-no"}}}
	ask := s.call("POST", path+"/messages", author, body, "legacy-ask")
	s.want(ask, 201, "")
	react := "/v1/messages/" + ask.str("id") + "/reactions/heart"
	s.want(s.call("PUT", react, author, nil, "legacy-reaction"), 200, "")
	reply := s.call("POST", path+"/messages", s.owner, map[string]any{"reply_to": ask.str("id"), "body": "PRIVATE-note", "answer": map[string]any{"option": 1}}, "")
	s.want(reply, 201, "")
	db, err := sql.Open("sqlite", s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := t.Context()
	if _, err = db.ExecContext(ctx, `UPDATE messages SET to_json='["all"]', recipients_json=NULL WHERE id=?`, reply.str("id")); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `UPDATE idempotency SET body=json_set(CAST(body AS TEXT),'$.body','PRIVATE-legacy','$.private_ask',NULL) WHERE key IN ('legacy-ask','legacy-reaction')`); err != nil {
		t.Fatal(err)
	}
	s.restart()
	for _, r := range []answer{s.call("POST", path+"/messages", author, body, "legacy-ask"), s.call("PUT", react, author, nil, "legacy-reaction")} {
		if r.header.Get("Idempotent-Replayed") != "true" || strings.Contains(r.raw, "PRIVATE-") || r.str("ask", "state") != "answered" {
			t.Fatalf("stale private replay: status %d", r.status)
		}
	}
	for _, url := range []string{"/v1/me/inbox", path + "/messages", path + "/events", path + "/threads"} {
		r := s.call("GET", url, other, nil, "")
		s.want(r, 200, "")
		if strings.Contains(r.raw, "PRIVATE-") || strings.Contains(r.raw, pendingOwner) {
			t.Errorf("legacy disclosure at %s", url)
		}
	}
}

func TestPrivateFileLinksAndArchive(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	tb := s.teamBoard()
	target := s.client(tb.sam)
	ctx := t.Context()
	file, err := target.PutFileWithBodyWithResponse(ctx, tb.board, &api.PutFileParams{Name: "shared.txt"}, "application/octet-stream", strings.NewReader("already shared"))
	mustStatus(t, file, err, 201)
	refs := []api.FileVersionSelector{{File: file.JSON201.Id}}
	ask, err := s.client(tb.mayaAgent.token).PostMessageWithResponse(ctx, tb.board, nil, api.PostMessageRequest{Body: "PRIVATE-attachment", Ask: &api.AskRequest{}, To: &[]string{"@sam"}, Files: &refs})
	mustStatus(t, ask, err, 201)
	if ask.JSON201.Files != nil {
		t.Fatal("requester's receipt includes files")
	}
	keys := []string{tb.sam, tb.maya, tb.mayaAgent.token, tb.samAg.token, s.owner}
	for _, key := range keys {
		f, err := s.client(key).GetFileWithResponse(ctx, tb.board, file.JSON201.Id)
		mustStatus(t, f, err, 200)
		if (len(f.JSON200.PostedIn) > 0) != (key == tb.sam) {
			t.Fatal("file linked outside the private ask")
		}
	}
	reply, err := target.PostMessageWithResponse(ctx, tb.board, nil, api.PostMessageRequest{Body: "PRIVATE-decision", ReplyTo: &ask.JSON201.Id})
	mustStatus(t, reply, err, 201)
	for _, key := range keys {
		listing, err := s.client(key).ListFilesWithResponse(ctx, tb.board, nil)
		mustStatus(t, listing, err, 200)
		if len(listing.JSON200.Files) != 1 || listing.JSON200.Files[0].Id != file.JSON201.Id {
			t.Fatal("the shared file must remain listed")
		}
		wantDecision := key == tb.sam || key == tb.mayaAgent.token
		if (listing.JSON200.Files[0].Freshness.AnswersSince == 1) != wantDecision || bytes.Contains(listing.Body, []byte("PRIVATE-")) {
			t.Fatal("file freshness did not preserve private decision visibility")
		}
	}
	archived, err := s.client(s.owner).ArchiveBoardWithResponse(ctx, tb.board, nil)
	mustStatus(t, archived, err, 200)
	format := api.ExportBoardParamsFormat("zip")
	doc, err := s.client(s.owner).ExportBoardWithResponse(ctx, tb.board, &api.ExportBoardParams{Format: &format})
	mustStatus(t, doc, err, 200)
	z, err := zip.NewReader(bytes.NewReader(doc.Body), int64(len(doc.Body)))
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range z.File {
		f, err := part.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("PRIVATE-")) {
			t.Fatalf("archive leaked ask in %s", part.Name)
		}
	}
}
