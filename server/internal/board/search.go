package board

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/leonidas1712/aboard/server/internal/apierr"
	"github.com/leonidas1712/aboard/server/internal/ids"
)

// MessageSearch selects a page within one board or all current memberships.
type MessageSearch struct {
	Query, Board, Cursor string
	Limit                int
}

// SearchPosition orders messages across boards, including ties within one millisecond.
type SearchPosition struct {
	At, BoardID string
	Seq         int64
}

// SearchCandidate carries the text, original recipients and thread privacy fields.
// RootOptions lets a decision name the chosen option without another read per answer.
type SearchCandidate struct {
	Message
	RootOptions []string
}

// SearchHit is a link to one visible message and a plain-text excerpt of it.
type SearchHit struct {
	SearchPosition
	Board, BoardTitle, MessageID, Snippet string
}

// SearchPage has a continuation only when another visible match exists.
type SearchPage struct {
	Items      []SearchHit
	NextCursor *string
}

// SearchMessages reads a single snapshot. The store streams candidates, while only
// text the caller may see can affect a match, its snippet or the continuation.
func (s *Service) SearchMessages(ctx context.Context, p Principal, req MessageSearch) (SearchPage, error) {
	req.Query = strings.TrimSpace(req.Query)
	if req.Query == "" || !utf8.ValidString(req.Query) || utf8.RuneCountInString(req.Query) > 256 || req.Limit < 1 || req.Limit > 50 {
		return SearchPage{}, apierr.New(400, "invalid_search", "The query or page size is invalid.", "Use 1 to 256 characters and a limit from 1 to 50.")
	}
	pattern, err := newSearchPattern(req.Query)
	if err != nil {
		return SearchPage{}, err
	}
	before, err := s.searchPosition(p, req)
	if err != nil {
		return SearchPage{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// Queue before acquiring a read transaction. Include queueing in the
	// search deadline so abandoned searches cannot block delivery.
	select {
	case s.searchSlots <- struct{}{}:
		defer func() { <-s.searchSlots }()
	case <-ctx.Done():
		return SearchPage{}, searchTimeout()
	}
	var page SearchPage
	err = s.st.Read(ctx, func(tx ReadTx) error {
		scope, err := s.searchScope(tx, p, req.Board)
		if err != nil {
			return err
		}
		boardIDs := make([]string, 0, len(scope))
		allOrdinary := true
		for id, reading := range scope {
			allOrdinary = allOrdinary && readsAll(reading.Board, reading.Reader)
			boardIDs = append(boardIDs, id)
		}
		return tx.SearchCandidates(boardIDs, allOrdinary, pattern.number, before, func(c SearchCandidate) bool {
			r := scope[c.BoardID]
			if r == nil {
				return true
			}
			text, ok := c.searchText(r.Board, r.Reader)
			if !ok {
				return true
			}
			pos := pattern.position(text)
			if pos < 0 {
				return true
			}
			if len(page.Items) == req.Limit {
				last := page.Items[len(page.Items)-1]
				page.NextCursor = ptr(s.searchCursor(p, req, last.SearchPosition))
				return false
			}
			page.Items = append(page.Items, SearchHit{
				SearchPosition: SearchPosition{At: c.At, BoardID: c.BoardID, Seq: c.Seq},
				Board:          r.Board.Name, BoardTitle: deref(r.Board.Title), MessageID: c.ID, Snippet: searchSnippet(text, pos, pattern.length),
			})
			return true
		})
	})
	if ctx.Err() != nil {
		return SearchPage{}, searchTimeout()
	}
	if err != nil {
		return SearchPage{}, err
	}
	return page, nil
}

func searchTimeout() error {
	return apierr.New(503, "search_timeout", "The search did not finish.", "Try again or select one board.")
}

func (s *Service) searchScope(tx ReadTx, p Principal, name string) (map[string]*Reading, error) {
	if name != "" {
		b, me, err := s.access(tx, p, name)
		if err != nil {
			return nil, err
		}
		return map[string]*Reading{b.ID: {Board: b, Reader: me}}, nil
	}
	person, err := caller(tx, p, stamp(s.clk.Now()))
	if err != nil {
		return nil, err
	}
	if p.Agent != nil {
		b, me, err := seatOf(tx, *p.Agent)
		if err != nil {
			return nil, err
		}
		return map[string]*Reading{b.ID: {Board: b, Reader: me}}, nil
	}
	boards, err := tx.BoardsOfHuman(person.ID)
	if err != nil {
		return nil, err
	}
	scope := make(map[string]*Reading, len(boards))
	for _, b := range boards {
		me, err := tx.HumanMember(b.ID, person.ID)
		if err != nil {
			return nil, err
		}
		if me.Status == StatusActive && lifecycleOf(b) != LifecycleDeleted {
			scope[b.ID] = &Reading{Board: b, Reader: me}
		}
	}
	return scope, nil
}

func (c SearchCandidate) searchText(b Board, me Member) (string, bool) {
	if c.canReadPayload(b, me) {
		return c.Body, true
	}
	// An asker's status, withdrawal and notes aren't searchable. Only the
	// original addressee's actual decision is available to the asker.
	if c.Private == nil || !c.canRead(b, me) || c.SenderID != c.Private.Person || c.Answer == nil || c.Answer.Withdrawn || c.ThreadRoot == nil || c.Answer.AskID != *c.ThreadRoot {
		return "", false
	}
	if n := c.Answer.Option; n != nil {
		if *n < 1 || *n > len(c.RootOptions) {
			return "", false
		}
		c.Answer.OptionText = &c.RootOptions[*n-1]
	}
	projectPrivate(&c.Message, me)
	return c.Body, true
}

type searchPattern struct {
	number int64
	fold   func(rune) rune
	text   string
	length int
}

func newSearchPattern(query string) (searchPattern, error) {
	digits, number := strings.CutPrefix(query, "#")
	if !number {
		digits, number = strings.CutPrefix(query, "№")
	}
	if number && digits != "" && strings.Trim(digits, "0123456789") == "" {
		n, err := strconv.ParseInt(digits, 10, 64)
		if err != nil || n < 1 {
			return searchPattern{}, apierr.New(400, "invalid_search", "The message number is out of range.", "Use a positive message number such as #12.")
		}
		return searchPattern{number: n}, nil
	}
	// Only case variants of characters in the query can contribute to a
	// match. Map each class to its first spelling in the query, so a literal
	// substring search also handles Unicode classes with more than two forms.
	classes := make(map[rune]rune)
	for _, r := range query {
		if _, ok := classes[r]; ok {
			continue
		}
		classes[r] = r
		for other := unicode.SimpleFold(r); other != r; other = unicode.SimpleFold(other) {
			classes[other] = r
		}
	}
	fold := func(r rune) rune {
		if repl, ok := classes[r]; ok {
			return repl
		}
		return r
	}
	return searchPattern{fold: fold, text: strings.Map(fold, query), length: utf8.RuneCountInString(query)}, nil
}

// Return a rune offset. Folding may change the byte width of a letter.
func (p searchPattern) position(text string) int {
	if p.number != 0 {
		return 0
	}
	body := strings.Map(p.fold, text)
	i := strings.Index(body, p.text)
	if i < 0 {
		return -1
	}
	return utf8.RuneCountInString(body[:i])
}

func searchSnippet(text string, pos, length int) string {
	const width = 160
	chars := []rune(text)
	if len(chars) <= width {
		return text
	}
	first := min(len(chars)-width, max(0, pos-max(0, width-length)/2))
	return string(chars[first : first+width])
}

// The signature binds a position to the reader and search without putting the
// query in the cursor. Membership and visibility are still checked on every page.
func (s *Service) searchCursor(p Principal, req MessageSearch, pos SearchPosition) string {
	data := strings.Join([]string{"1", pos.At, pos.BoardID, strconv.FormatInt(pos.Seq, 10)}, "|")
	token := base64.RawURLEncoding.EncodeToString([]byte(data))
	reader := p.personID()
	if p.Agent != nil {
		reader = p.Agent.ID
	}
	return token + "." + ids.Digest(s.key, strings.Join([]string{"search", s.cfg.ServerID, reader, req.Board, token, req.Query}, "\x00"))
}

func (s *Service) searchPosition(p Principal, req MessageSearch) (SearchPosition, error) {
	if req.Cursor == "" {
		return SearchPosition{}, nil
	}
	invalid := apierr.New(400, "invalid_search_cursor", "The cursor doesn't match this search.", "Start the search again without a cursor.")
	if len(req.Cursor) > 1024 {
		return SearchPosition{}, invalid
	}
	token, _, _ := strings.Cut(req.Cursor, ".")
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return SearchPosition{}, invalid
	}
	fields := strings.Split(string(raw), "|")
	if len(fields) != 4 || fields[0] != "1" {
		return SearchPosition{}, invalid
	}
	seq, err := strconv.ParseInt(fields[3], 10, 64)
	pos := SearchPosition{At: fields[1], BoardID: fields[2], Seq: seq}
	if err != nil || seq < 1 || !hmac.Equal([]byte(req.Cursor), []byte(s.searchCursor(p, req, pos))) {
		return SearchPosition{}, invalid
	}
	return pos, nil
}
