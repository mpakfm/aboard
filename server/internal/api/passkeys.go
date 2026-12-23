package api

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	wa "github.com/go-webauthn/webauthn/webauthn"

	"github.com/leonidas1712/aboard/server/internal/board"
)

type pkUser struct {
	ID, Name, Key string
	Credential    wa.Credential
}

func (u pkUser) WebAuthnID() []byte          { return []byte(u.ID) }
func (u pkUser) WebAuthnName() string        { return u.Name }
func (u pkUser) WebAuthnDisplayName() string { return "@" + u.Name }
func (u pkUser) WebAuthnCredentials() []wa.Credential {
	if len(u.Credential.ID) == 0 {
		return nil
	}
	return []wa.Credential{u.Credential}
}

type pkFlow struct {
	User  pkUser
	Data  wa.SessionData
	Until time.Time
}
type pkEndpoint struct {
	options Options
	wa      *wa.WebAuthn
	limits  signInLimits
	path    string
	mu      sync.Mutex
	flows   map[string]pkFlow
	keys    map[string]pkUser
}

func installPasskeys(mux *http.ServeMux, o Options, limits signInLimits) error {
	dir := o.PasskeyDir
	if dir == "" {
		return nil
	}
	origin, e := url.Parse(o.PublicOrigin)
	if e != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.Path != "" || !filepath.IsAbs(dir) {
		return errors.New("passkeys require a public HTTPS origin and absolute directory")
	}
	w, e := wa.New(&wa.Config{
		RPID: origin.Hostname(), RPDisplayName: "Aboard", RPOrigins: []string{o.PublicOrigin},
		AuthenticatorSelection: protocol.AuthenticatorSelection{UserVerification: protocol.VerificationRequired, ResidentKey: protocol.ResidentKeyRequirementRequired, RequireResidentKey: protocol.ResidentKeyRequired()},
	})
	if e != nil {
		return e
	}
	dir = filepath.Clean(dir)
	if e := os.MkdirAll(dir, 0o700); e != nil {
		return e
	}
	p := &pkEndpoint{options: o, wa: w, limits: limits, path: filepath.Join(dir, "credentials.json"), flows: map[string]pkFlow{}, keys: map[string]pkUser{}}
	raw, e := os.ReadFile(p.path)
	if e == nil {
		if json.Unmarshal(raw, &p.keys) != nil || p.keys == nil {
			return errors.New("invalid passkey registry")
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	mux.Handle("/passkeys/", p)
	return nil
}
func encodeID(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// Caller serializes the whole read/verify/write operation. One Aboard process.
func (p *pkEndpoint) save(u pkUser) error {
	next := make(map[string]pkUser, len(p.keys)+1)
	for id, k := range p.keys {
		next[id] = k
	}
	next[encodeID(u.Credential.ID)] = u
	f, e := os.CreateTemp(filepath.Dir(p.path), ".registry-*")
	if e != nil {
		return e
	}
	defer func() { _ = os.Remove(f.Name()) }()
	e = json.NewEncoder(f).Encode(next)
	if e == nil {
		e = f.Sync()
	}
	if err := f.Close(); e == nil {
		e = err
	}
	if e == nil {
		e = os.Rename(f.Name(), p.path)
	}
	if e == nil {
		p.keys = next
	}
	return e
}

const flowCookie = "__Host-aboard_passkey"

func (p *pkEndpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	sc := cookieFor(r, p.options.PublicOrigin)
	if r.Method != "POST" || sameOrigin(r, sc) != nil || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-Aboard-Passkey") != "1" {
		w.WriteHeader(403)
		return
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if !p.limits.allow(host) {
		w.WriteHeader(429)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 65536)
	raw, e := io.ReadAll(r.Body)
	if e != nil {
		w.WriteHeader(400)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if !p.run(w, r, sc) {
		p.limits.failedAttempt(host)
		w.WriteHeader(401)
	}
}

func (p *pkEndpoint) run(w http.ResponseWriter, r *http.Request, sc sessionCookie) bool {
	svc := p.options.Service
	current := ""
	if c, e := r.Cookie(sc.name); e == nil && strings.HasPrefix(c.Value, "abb_") {
		if a, e := svc.Authenticate(r.Context(), c.Value); e == nil && a.Browser && a.Human != nil {
			current = a.Human.ID
		}
	}
	var u pkUser
	action := r.URL.Path
	if action == "/passkeys/register" {
		var in struct{ Key string }
		if json.NewDecoder(r.Body).Decode(&in) != nil || !strings.HasPrefix(in.Key, "abh_") {
			return false
		}
		a, e := svc.Authenticate(r.Context(), in.Key)
		if e != nil || a.Human == nil || a.Human.Role == board.ServerGuest || a.Browser || a.KeyID == "" || (current != "" && current != a.Human.ID) {
			return false
		}
		u = pkUser{ID: a.Human.ID, Key: a.KeyID, Name: a.Human.Name}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	for id, f := range p.flows {
		if !now.Before(f.Until) {
			delete(p.flows, id)
		}
	}
	if action == "/passkeys/register" || action == "/passkeys/login" {
		if len(p.flows) >= 512 {
			return false
		}
		var opt any
		var session *wa.SessionData
		var err error
		if u.ID != "" {
			var excluded []protocol.CredentialDescriptor
			for _, k := range p.keys {
				if k.ID == u.ID && k.Key == u.Key {
					excluded = append(excluded, k.Credential.Descriptor())
				}
			}
			opt, session, err = p.wa.BeginRegistration(u, wa.WithExclusions(excluded))
		} else {
			opt, session, err = p.wa.BeginDiscoverableLogin(wa.WithUserVerification(protocol.VerificationRequired))
		}
		if err != nil {
			return false
		}
		id := rand.Text()
		p.flows[id] = pkFlow{u, *session, now.Add(2 * time.Minute)}
		http.SetCookie(w, &http.Cookie{Name: flowCookie, Value: id, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 120})
		_ = json.NewEncoder(w).Encode(opt)
		return true
	}
	if action != "/passkeys/finish" {
		return false
	}
	cookie, err := r.Cookie(flowCookie)
	if err != nil {
		return false
	}
	f, ok := p.flows[cookie.Value]
	delete(p.flows, cookie.Value)
	if !ok {
		return false
	}
	u = f.User
	var cred *wa.Credential
	if u.ID != "" {
		cred, err = p.wa.FinishRegistration(u, f.Data, r)
		if err != nil {
			return false
		}
		if _, exists := p.keys[encodeID(cred.ID)]; exists {
			return false
		}
	} else {
		cred, err = p.wa.FinishDiscoverableLogin(func(id, h []byte) (wa.User, error) {
			k, found := p.keys[encodeID(id)]
			if !found || !bytes.Equal(k.WebAuthnID(), h) {
				return nil, errors.New("unknown passkey")
			}
			u = k
			return k, nil
		}, f.Data, r)
		if err != nil || cred.Authenticator.CloneWarning {
			return false
		}
	}
	if !cred.Flags.UserVerified || !cred.Flags.UserPresent {
		return false
	}
	u.Credential = *cred
	// A signed-in person enrolling a key keeps their current browser session.
	if f.User.ID != "" && current != "" {
		if current != u.ID || p.save(u) != nil {
			return false
		}
		w.WriteHeader(204)
		return true
	}
	s, e := svc.StartPasskeySession(r.Context(), u.ID, u.Key, current)
	if e != nil {
		return false
	}
	if p.save(u) != nil {
		return false
	}
	expires, e := time.Parse(time.RFC3339, s.Session.ExpiresAt)
	if e != nil {
		return false
	}
	w.Header().Add("Set-Cookie", sc.cookie(s.Token, expires, p.options.Clock.Now()))
	w.WriteHeader(204)
	return true
}
