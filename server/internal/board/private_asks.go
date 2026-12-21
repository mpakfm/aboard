package board

import (
	"errors"

	"github.com/leonidas1712/aboard/server/internal/rules"
)

// PrivateAsk identifies the two original memberships of a human-directed ask.
// The store derives it from the thread root, including for pre-upgrade replies.
// A name, role, owner or later recipient list never substitutes for either id.
type PrivateAsk struct {
	Asker  string
	Person string
}

// canRead permits a message projection. Only the person asked may see raw data.
// The SQLite page and count predicates implement the same boundary before LIMIT.
func (m Message) canRead(b Board, me Member) bool {
	if a := m.Private; a != nil {
		if me.ID == a.Person {
			return true
		}
		return me.ID == a.Asker && (m.SenderID == a.Asker || m.SenderID == a.Person && m.Answer != nil)
	}
	return rules.CanRead(b.Policy, m.To, m.SenderID, me.Rules(), m.Recipients)
}

func (m Message) canReadPayload(b Board, me Member) bool {
	return m.canRead(b, me) && (m.Private == nil || m.Private.Person == me.ID)
}

// privateReply binds the actual delivery to the original seat before mentions,
// task inheritance or an explicit target can involve a third member.
func privateReply(tx ReadTx, b Board, me Member, orig Message, in NewMessage) ([]string, error) {
	if !orig.canRead(b, me) {
		return nil, messageNotFound()
	}
	other := orig.Private.Asker
	if me.ID == other {
		other = orig.Private.Person
		if in.Answer != nil && in.Answer.Withdrawn {
			other = me.ID
		}
	}
	peer, err := tx.MemberByID(other)
	if errors.Is(err, ErrNotFound) || err == nil && (peer.Status != StatusActive || peer.BoardID != b.ID) {
		return nil, askError(409, "ask_closed", "The other member is no longer on this board.")
	}
	if err != nil {
		return nil, err
	}
	return []string{"@" + peer.Name}, nil
}

const ownerPending = "Ожидает согласования владельца"

// projectPrivate builds a status from a small set of public envelope fields.
// Do not copy the full message and try to remember every possible attachment.
func projectPrivate(m *Message, me Member) {
	a := m.Private
	if a == nil || me.ID == a.Person {
		return
	}
	if me.ID != a.Asker {
		*m = Message{
			ID: m.ID, BoardID: m.BoardID, Seq: m.Seq, At: m.At,
			SenderID: m.SenderID, SenderName: m.SenderName, SenderKind: m.SenderKind,
			Private: &PrivateAsk{}, Body: ownerPending, To: []string{},
			About: []TaskTag{}, Redactions: []Redaction{},
		}
		return
	}
	m.Mentions = nil
	m.Files = nil
	m.Reactions = nil
	m.Redactions = []Redaction{}
	m.About = []TaskTag{}
	if m.Ask != nil {
		ask := m.Ask
		m.Body = ownerPending
		if ask.State != "open" {
			m.Body = "Согласование завершено"
		}
		ask.Options = []string{}
		// Expiry emits no answer. A reconnecting asker must be able to
		// recover its own plan without mistaking it for human consent.
		if ask.State == "went_with" {
			m.Body = "Срок ожидания истёк"
		} else {
			ask.GoingWith = nil
		}
		ask.AnswerOption = nil
		m.Urgent = false
	} else if m.Answer != nil && m.SenderID == a.Person {
		// A note alongside a choice is not part of the selected option. Without
		// options the written reply itself is the decision.
		if m.Answer.OptionText != nil {
			m.Body = *m.Answer.OptionText
		}
		m.To = []string{"@" + me.Name}
	}
}
