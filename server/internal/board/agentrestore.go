package board

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/leonidas1712/aboard/server/internal/apierr"
	"github.com/leonidas1712/aboard/server/internal/events"
	"github.com/leonidas1712/aboard/server/internal/ids"
)

// AgentRestore authorizes one named join. Only the joining client gets a token.
type AgentRestore struct{ KeyID, Until string }

func canRestoreAgent(owner, m Member) bool {
	return owner.Kind == "human" && owner.Status == StatusActive && m.HumanID == owner.HumanID &&
		m.BoardID == owner.BoardID && recoverableAgent(m)
}

func recoverableAgent(m Member) bool {
	return m.Kind == "agent" && m.RemovedAt != nil &&
		(m.Status == StatusRemoved && deref(m.RemovedBy) == RemovedByPerson ||
			m.Status == StatusLeft && deref(m.RemovedBy) == RemovedBySelf)
}

func restoreUntil(tx ReadTx, m Member, now string) (string, error) {
	r, err := tx.AgentRestore(m.ID)
	if err != nil || r.Until <= now {
		return "", err
	}
	k, err := workingKey(tx, r.KeyID, now)
	if errors.Is(err, ErrNotFound) || (err == nil && k.HumanID != m.HumanID) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return r.Until, nil
}

func removalChanged() error {
	return apierr.New(http.StatusConflict, "agent_removal_changed", "This removal cannot be restored.", "Refresh Show removed and check the owner and removal date.")
}

func (s *Service) restoreTarget(tx ReadTx, p Principal, room, id string, removedAt time.Time) (Member, error) {
	if err := requireHuman(p); err != nil {
		return Member{}, err
	}
	b, me, err := s.access(tx, p, room)
	if err != nil {
		return Member{}, err
	}
	if err := requireActive(b); err != nil {
		return Member{}, err
	}
	person, err := caller(tx, p, stamp(s.clk.Now()))
	if err != nil {
		return Member{}, err
	}
	m, err := tx.MemberByID(id)
	if errors.Is(err, ErrNotFound) || (err == nil && (m.BoardID != b.ID || m.Kind != "agent")) {
		return Member{}, agentNotFound(id, b.Name)
	}
	if err != nil {
		return Member{}, err
	}
	if person.ID != m.HumanID || person.Role == ServerGuest || p.Pairing != nil {
		return Member{}, apierr.New(http.StatusForbidden, "agent_owner_required", "Only this agent's person can restore it.", "Sign in as the agent's owner.")
	}
	if !canRestoreAgent(me, m) || *m.RemovedAt != stamp(removedAt) {
		return Member{}, removalChanged()
	}
	return m, nil
}

// RestoreAgent authorizes or cancels a reconnect. The seat stays removed until
// the owner's client joins. A second confirmation never extends a live grant.
func (s *Service) RestoreAgent(ctx context.Context, p Principal, room, id string, removedAt time.Time, cancel bool) (name, until string, err error) {
	err = s.writeBookkeepingAs(ctx, p, func(tx Tx) error {
		m, err := s.restoreTarget(tx, p, room, id, removedAt)
		if err != nil {
			return err
		}
		name = m.Name
		if cancel {
			return tx.SetAgentRestore(id, AgentRestore{})
		}
		now := s.clk.Now()
		until, err = restoreUntil(tx, m, stamp(now))
		if err != nil || until != "" {
			return err
		}
		until = stamp(now.Add(10 * time.Minute))
		return tx.SetAgentRestore(id, AgentRestore{KeyID: p.KeyID, Until: until})
	})
	return name, until, err
}

// CheckAgentRestoreReplay never presents a cancelled or consumed grant as live.
func (s *Service) CheckAgentRestoreReplay(ctx context.Context, p Principal, room, id string, removedAt time.Time, deadline *time.Time) error {
	return s.st.Read(ctx, func(tx ReadTx) error {
		m, err := s.restoreTarget(tx, p, room, id, removedAt)
		if err != nil {
			return err
		}
		until, err := restoreUntil(tx, m, stamp(s.clk.Now()))
		if err != nil {
			return err
		}
		if deadline == nil && until != "" || deadline != nil && stamp(*deadline) != until {
			return removalChanged()
		}
		return nil
	})
}

// tryRestoreAgent returns an empty result for ordinary joins. Only canonical
// names, never aliases, implicit allocation or pairing codes, select a seat.
func (s *Service) tryRestoreAgent(tx Tx, b *Board, owner Member, in JoinInput, keyID string, now time.Time) (Joined, error) {
	if in.Name == "" {
		return Joined{}, nil
	}
	m, err := tx.MemberByName(b.ID, in.Name)
	if errors.Is(err, ErrNotFound) || (err == nil && !canRestoreAgent(owner, m)) {
		return Joined{}, nil
	}
	if err != nil {
		return Joined{}, err
	}
	// A stale restore command must not fall through to ordinary delegated
	// reuse, which would rotate a different agent's credential.
	sameSession := false
	if in.Session != "" {
		prior, err := tx.SeatForSession(b.ID, owner.HumanID, in.Session)
		if err == nil && prior.ID != m.ID {
			return Joined{}, apierr.New(http.StatusConflict, "restore_session_conflict", "This session already belongs to another agent on this board.", "Open a new session and join with the removed agent's name.")
		}
		if err != nil && !errors.Is(err, ErrNotFound) {
			return Joined{}, err
		}
		sameSession = err == nil
	}
	until, err := restoreUntil(tx, m, stamp(now))
	if err != nil {
		return Joined{}, err
	}
	if until == "" {
		if sameSession {
			return Joined{}, agentRemoved(m, b.Name)
		}
		return Joined{}, apierr.New(http.StatusConflict, "name_taken", "This name belongs to your removed agent.", restoreHint)
	}
	if _, ok := b.Roles[deref(m.Role)]; !ok {
		return Joined{}, roleNotFound(deref(m.Role))
	}
	token, err := s.gen.Token("aba")
	if err != nil {
		return Joined{}, err
	}
	if err := tx.RestoreAgent(m.ID, ids.Digest(s.key, token), keyID, in.Session, in.Harness, stamp(now)); err != nil {
		return Joined{}, err
	}
	agent, err := tx.MemberByID(m.ID)
	if err != nil {
		return Joined{}, err
	}
	if _, err := s.append(tx, b, events.AgentRestored, actorOf(owner), now, map[string]any{
		"member_id": m.ID, "person_id": m.HumanID, "name": m.Name,
	}); err != nil {
		return Joined{}, err
	}
	return finishJoin(tx, b, agent, token, m.ID)
}
