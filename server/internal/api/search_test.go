package api_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/leonidas1712/aboard/server/internal/api"
)

const searchPath = "/v1/search/messages"

func (s *testServer) search(token string, req api.MessageSearchRequest) api.MessageSearchPage {
	s.t.Helper()
	r := s.call("POST", searchPath, token, req, "search-read")
	s.want(r, 200, "")
	if r.header.Get("Cache-Control") != "no-store" || r.header.Get("Idempotent-Replayed") != "" {
		s.t.Fatal("search response may have been cached or replayed")
	}
	var page api.MessageSearchPage
	if err := json.Unmarshal([]byte(r.raw), &page); err != nil || page.Items == nil {
		s.t.Fatalf("invalid search page: %v %s", err, r.raw)
	}
	return page
}

func (s *testServer) searchPost(token, name string, data map[string]any) answer {
	s.t.Helper()
	r := s.call("POST", "/v1/boards/"+name+"/messages", token, data, "")
	s.want(r, 201, "")
	return r
}

func (s *testServer) checkHits(token, query string, expected ...answer) {
	s.t.Helper()
	page := s.search(token, api.MessageSearchRequest{Query: query})
	sameID := func(hit api.MessageSearchHit, want answer) bool {
		return hit.MessageId == want.str("id")
	}
	if page.NextCursor != nil || !slices.EqualFunc(page.Items, expected, sameID) {
		s.t.Fatalf("search %q got %v, want %d messages on one page", query, page, len(expected))
	}
}

func TestMessageSearchLiteralAndNumber(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	var names []string
	needle := "«Ёж» 100%_ \"HeLLo\" [x] <b>"
	query := "«ёж» 100%_ \"hello\" [X] <b>"
	for _, name := range []string{"east", "west"} {
		s.want(s.call("POST", "/v1/boards", s.owner, map[string]any{"name": name, "title": "Title " + name}, ""), 201, "")
		root := s.searchPost(s.owner, name, map[string]any{"body": "parent"})
		reply := s.searchPost(s.owner, name, map[string]any{"body": strings.Repeat("😀", 190) + needle + strings.Repeat("я", 200), "reply_to": root.str("id"), "to": []string{"all"}})
		names = append(names, name)
		req := api.MessageSearchRequest{Query: " " + query + " ", Board: &name}
		page := s.search(s.owner, req)
		if len(page.Items) != 1 {
			t.Fatalf("missing reply: %+v", page)
		}
		hit := page.Items[0]
		if hit.Board != name || hit.BoardTitle != "Title "+name || hit.MessageId != reply.str("id") || hit.BoardId == "" || float64(hit.Seq) != reply.body["seq"] || !hit.At.Equal(s.clock.Now()) || !strings.Contains(hit.Snippet, needle) || utf8.RuneCountInString(hit.Snippet) > 160 {
			t.Fatalf("reply metadata or snippet: %+v", hit)
		}
		s.searchPost(s.owner, name, map[string]any{"body": "«Ёж» 100aa \"hello\" [X] <b>"})
	}
	hits := s.search(s.owner, api.MessageSearchRequest{Query: query}).Items
	if len(hits) != 2 || hits[0].BoardId <= hits[1].BoardId || hits[0].Seq != hits[1].Seq {
		t.Fatalf("equal timestamps: %+v", hits)
	}
	for _, prefix := range []string{"#", "№"} {
		req := api.MessageSearchRequest{Query: fmt.Sprint(prefix, hits[0].Seq)}
		if got := s.search(s.owner, req).Items; len(got) != 2 || got[0].MessageId != hits[0].MessageId || got[1].MessageId != hits[1].MessageId {
			t.Fatalf("number: %+v", got)
		}
		req.Board = &names[0]
		if got := s.search(s.owner, req).Items; len(got) != 1 || got[0].Board != names[0] {
			t.Fatalf("board number: %+v", got)
		}
	}
	s.checkHits(s.owner, "#1")
	text := s.searchPost(s.owner, names[0], map[string]any{"body": "ticket 473"})
	s.checkHits(s.owner, "473", text)
	s.checkHits(s.owner, "#473")
	s.checkHits(s.owner, "КЕЙС")
}

func TestMessageSearchPagesAndAccess(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	maya := s.addHuman("maya")
	open := s.openBoard(s.owner)
	hidden := s.privateBoard(s.owner)
	another := s.openBoard(s.owner)
	for _, name := range []string{open, hidden, another} {
		s.searchPost(s.owner, name, map[string]any{"body": "hidden post sample"})
	}
	s.checkHits(maya, "sample")
	s.want(s.call("POST", searchPath, maya, api.MessageSearchRequest{Query: "sample", Board: &open}, ""), 403, "not_on_board")
	s.want(s.call("POST", searchPath, maya, api.MessageSearchRequest{Query: "sample", Board: &hidden}, ""), 404, "board_not_found")
	seat := s.joinBoard(maya, open, "member", nil).JSON201.Token
	path := "/v1/boards/" + open
	older := s.searchPost(s.owner, open, map[string]any{"body": "older sample"})
	before := s.call("GET", path, maya, nil, "")
	req := api.MessageSearchRequest{Query: "sample", Limit: ptr(1)}
	page := s.search(maya, req)
	if len(page.Items) != 1 || page.Items[0].MessageId != older.str("id") || page.NextCursor == nil {
		t.Fatalf("first page: %+v", page)
	}
	after := s.call("GET", path, maya, nil, "")
	for _, key := range []string{"head_seq", "unread", "read_up_to"} {
		if before.body[key] != after.body[key] {
			t.Errorf("%s changed by search", key)
		}
	}
	req.Cursor = page.NextCursor
	s.checkHits(seat, "older", older)
	s.want(s.call("POST", searchPath, seat, req, ""), 400, "invalid_search_cursor")
	s.want(s.call("POST", searchPath, s.owner, req, ""), 400, "invalid_search_cursor")
	s.want(s.call("POST", searchPath, maya, api.MessageSearchRequest{Query: "other", Cursor: req.Cursor}, ""), 400, "invalid_search_cursor")
	s.want(s.call("POST", searchPath, maya, api.MessageSearchRequest{Query: "sample", Board: &open, Cursor: req.Cursor}, ""), 400, "invalid_search_cursor")
	s.clock.Advance(time.Second)
	newer := s.searchPost(s.owner, open, map[string]any{"body": "newer sample"})
	tail := s.search(maya, req)
	if len(tail.Items) != 1 || tail.Items[0].Snippet != "hidden post sample" || tail.NextCursor != nil {
		t.Fatalf("continuation: %+v", tail)
	}
	s.want(s.call("DELETE", "/v1/messages/"+older.str("id"), s.owner, nil, ""), 200, "")
	s.checkHits(maya, fmt.Sprint("#", older.body["seq"]))
	s.checkHits(maya, "Сообщение удалено")
	s.checkHits(maya, "older")
	s.want(s.call("DELETE", path+"/people/maya", s.owner, nil, ""), 200, "")
	if got := s.search(maya, req); len(got.Items) != 0 || got.NextCursor != nil {
		t.Fatal("lost access between pages")
	}
	s.checkHits(maya, "sample")
	if r := s.call("POST", searchPath, seat, api.MessageSearchRequest{Query: "sample"}, ""); r.status != 401 && r.status != 404 && r.status != 403 {
		t.Errorf("seat remained active after owner left: %d", r.status)
	}
	s.want(s.call("POST", path+"/archive", s.owner, nil, ""), 200, "")
	s.checkHits(s.owner, "newer", newer)
	s.want(s.call("POST", path+"/delete", s.owner, nil, ""), 200, "")
	s.checkHits(s.owner, "newer")
}

func TestMessageSearchPrivateDecisions(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name, author, outsider := s.pair("starter")
	post := func(token string, data map[string]any) answer { return s.searchPost(token, name, data) }
	first := post(s.owner, map[string]any{"body": "first visible"})
	second := post(s.owner, map[string]any{"body": "next visible"})
	req := api.MessageSearchRequest{Query: "visible", Limit: ptr(1)}
	before := s.search(outsider, req)
	ask := post(author, map[string]any{"body": "visible-secret", "ask": map[string]any{"options": []string{"choice-one", "choice-two"}}})
	s.checkHits(author, "visible-secret")
	s.checkHits(outsider, pendingOwner)
	s.checkHits(author, fmt.Sprint("#", ask.body["seq"]))
	s.checkHits(s.owner, "visible-secret", ask)
	decision := post(s.owner, map[string]any{"body": "visible-note", "reply_to": ask.str("id"), "answer": map[string]any{"option": 2}})
	nested := post(s.owner, map[string]any{"body": "visible-nested", "reply_to": decision.str("id")})
	s.checkHits(s.owner, "visible", nested, decision, ask, second, first)
	s.checkHits(author, "visible", second, first)
	s.checkHits(author, "choice-one")
	s.checkHits(author, "choice-two", decision)
	number := fmt.Sprint("№", decision.body["seq"])
	if got := s.search(author, api.MessageSearchRequest{Query: number}).Items; len(got) != 1 || got[0].Snippet != "choice-two" {
		t.Fatalf("private decision snippet: %+v", got)
	}
	s.checkHits(outsider, number)
	s.checkHits(outsider, "choice-two")
	after := s.search(outsider, req)
	if !slices.Equal(before.Items, after.Items) || before.NextCursor == nil || after.NextCursor == nil || *before.NextCursor != *after.NextCursor {
		t.Fatal("hidden rows changed page contents or cursor")
	}
	next := post(author, map[string]any{"body": "text-question", "ask": map[string]any{}})
	free := post(s.owner, map[string]any{"body": "free decision", "reply_to": next.str("id")})
	s.checkHits(author, "free decision", free)
	s.checkHits(outsider, "free decision")
	db, err := sql.Open("sqlite", s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var saved int
	if err := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM idempotency WHERE key='search-read'").Scan(&saved); err != nil || saved != 0 {
		t.Fatalf("search saved %d responses: %v", saved, err)
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE messages SET ask_json=json_set(ask_json,'$.to','missing') WHERE id=?", ask.str("id")); err != nil {
		t.Fatal(err)
	}
	s.checkHits(s.owner, "visible", second, first)
	s.checkHits(author, "choice-two")
}

func TestMessageSearchChecksAgentSeat(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name, writer, reviewer := s.pair("recommended")
	other := s.openBoard(s.owner)
	s.searchPost(s.owner, other, map[string]any{"body": "seat-never"})
	targeted := s.searchPost(s.owner, name, map[string]any{"body": "seat-only", "to": []string{"@writer"}})
	owner := s.searchPost(s.owner, name, map[string]any{"body": "seat-owner", "to": []string{"owner:alex"}})
	s.checkHits(writer, "seat-", owner, targeted)
	s.checkHits(reviewer, "seat-", owner)
	s.checkHits(reviewer, fmt.Sprint("#", targeted.body["seq"]))
	s.want(s.call("POST", searchPath, writer, api.MessageSearchRequest{Query: "seat-", Board: &other}, ""), 404, "board_not_found")
	s.want(s.call("POST", searchPath, s.delegate(s.owner), api.MessageSearchRequest{Query: "seat-"}, ""), 403, "forbidden")
}

func TestMessageSearchValidationAndCookie(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	req := api.MessageSearchRequest{Query: "needle"}
	s.want(s.call("POST", searchPath, "", req, ""), 401, "unauthorized")
	b := s.cookieBrowser(s.owner)
	if got := b.do("POST", searchPath, req); got.status != 200 {
		t.Fatalf("browser search: %s", got.raw)
	}
	b.csrf = ""
	if got := b.do("POST", searchPath, req); got.status != 403 || got.code() != "csrf_token_invalid" {
		t.Fatal("search omitted CSRF")
	}
	for _, q := range []api.MessageSearchRequest{
		{},
		{Query: "   "},
		{Query: "#0"},
		{Query: "№999999999999999999999999999999999999999999"},
		{Query: "needle" + strings.Repeat("я", 251)},
		{Query: "needle", Limit: ptr(51)},
		{Query: "needle", Limit: ptr(0)},
		{Query: "needle", Cursor: ptr("bad")},
		{Query: "needle", Cursor: ptr(strings.Repeat("z", 1025))},
	} {
		got := s.call("POST", searchPath, s.owner, q, "")
		if got.status != http.StatusBadRequest || got.code() == "" || got.str("error", "hint") == "" || strings.Contains(got.raw, "needle") {
			t.Errorf("invalid search: %s", got.raw)
		}
	}
	s.checkHits(s.owner, "needle")
}

func TestMessageSearchContinuesAcrossBoards(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	names := []string{s.openBoard(s.owner), s.openBoard(s.owner)}
	for i := range 7 {
		s.searchPost(s.owner, names[i%2], map[string]any{"body": fmt.Sprintf("page-%d KKK ςΣσ", i)})
	}
	req := api.MessageSearchRequest{Query: "kkk Σςσ"}
	all := s.search(s.owner, req)
	if len(all.Items) != 7 {
		t.Fatalf("unicode search returned %d/7", len(all.Items))
	}
	req.Limit = ptr(2)
	first := s.search(s.owner, req)
	if first.NextCursor == nil {
		t.Fatal("missing continuation")
	}
	bad := req
	bad.Cursor = ptr(*first.NextCursor + "X")
	s.want(s.call("POST", searchPath, s.owner, bad, ""), 400, "invalid_search_cursor")
	s.clock.Advance(time.Second)
	s.searchPost(s.owner, names[0], map[string]any{"body": "newer KKK ΣΣΣ"})
	// The last shown message need not still exist to use its position.
	s.want(s.call("DELETE", "/v1/messages/"+first.Items[1].MessageId, s.owner, nil, ""), 200, "")
	s.want(s.call("DELETE", "/v1/messages/"+all.Items[2].MessageId, s.owner, nil, ""), 200, "")
	s.restart()
	got := first.Items
	for cursor := first.NextCursor; cursor != nil; {
		req.Cursor = cursor
		part := s.search(s.owner, req)
		if len(part.Items) == 0 || len(got) >= len(all.Items) {
			t.Fatal("cursor made no progress")
		}
		got = append(got, part.Items...)
		cursor = part.NextCursor
	}
	if !slices.Equal(got, slices.Delete(all.Items, 2, 3)) {
		t.Fatal("lost, duplicated or stale result on continuation")
	}
}
