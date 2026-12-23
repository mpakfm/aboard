package api

import (
	"context"
	"crypto/ecdh"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	wp "github.com/SherClockHolmes/webpush-go"

	"github.com/leonidas1712/aboard/server/internal/board"
)

//go:embed notify-sw.js
var pushWorker []byte

type device struct {
	User, Session, Expiry string
	Sub                   wp.Subscription
}
type pushData struct {
	Private, Public string
	Devices         map[string]device
}
type pushHub struct {
	mu     sync.Mutex
	data   pushData
	path   string
	svc    *board.Service
	origin string
	client wp.HTTPClient
	jobs   chan board.Message
}

func (p *pushHub) persist() error {
	f, err := os.CreateTemp(filepath.Dir(p.path), ".push-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	err = json.NewEncoder(f).Encode(p.data)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), p.path)
	}
	return err
}

func newPush(ctx context.Context, o Options) (*pushHub, error) {
	dir := o.PushDir
	if dir == "" {
		return nil, nil
	}
	if !filepath.IsAbs(dir) || !strings.HasPrefix(o.PublicOrigin, "https://") {
		return nil, errors.New("push requires absolute directory and HTTPS")
	}
	dir = filepath.Clean(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	p := &pushHub{
		path: filepath.Join(dir, "push.json"), svc: o.Service, origin: o.PublicOrigin, jobs: make(chan board.Message, 128),
		client: &http.Client{Timeout: 7 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
	buf, err := os.ReadFile(p.path)
	if errors.Is(err, os.ErrNotExist) {
		p.data.Devices = map[string]device{}
		p.data.Private, p.data.Public, err = wp.GenerateVAPIDKeys()
		if err == nil {
			err = p.persist()
		}
	} else if err == nil {
		err = json.Unmarshal(buf, &p.data)
	}
	if err != nil || p.data.Devices == nil || p.data.Private == "" || p.data.Public == "" {
		return nil, errors.New("push registry unavailable")
	}
	for range 2 {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case m := <-p.jobs:
					p.deliver(ctx, m)
				}
			}
		}()
	}
	return p, nil
}

func validSubscription(s wp.Subscription) bool {
	u, e := url.Parse(s.Endpoint)
	if e != nil || len(s.Endpoint) > 2500 || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.RawPath != "" || strings.Contains(u.Path, "..") {
		return false
	}
	switch u.Host {
	case "fcm.googleapis.com":
		if !strings.HasPrefix(u.Path, "/fcm/send/") && !strings.HasPrefix(u.Path, "/wp/") {
			return false
		}
	case "web.push.apple.com":
		if len(u.Path) < 8 {
			return false
		}
	case "updates.push.services.mozilla.com":
		if !strings.HasPrefix(u.Path, "/wpush/") {
			return false
		}
	default:
		return false
	}
	auth, e := base64.RawURLEncoding.DecodeString(s.Keys.Auth)
	if e != nil || len(auth) != 16 {
		return false
	}
	raw, e := base64.RawURLEncoding.DecodeString(s.Keys.P256dh)
	if e != nil {
		return false
	}
	_, e = ecdh.P256().NewPublicKey(raw)
	return e == nil
}

func (p *pushHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path == "/aboard-notify.js" && r.Method == "GET" {
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = w.Write(pushWorker)
		return
	}
	sc := cookieFor(r, p.origin)
	cookie, e := r.Cookie(sc.name)
	if e != nil || !strings.HasPrefix(cookie.Value, "abb_") || checkCSRF(r, p.svc, sc, cookie.Value) != nil {
		w.WriteHeader(403)
		return
	}
	a, e := p.svc.Authenticate(r.Context(), cookie.Value)
	if e != nil || !a.Browser || a.Human == nil {
		w.WriteHeader(401)
		return
	}
	now, e := p.svc.CurrentBrowserSession(r.Context(), a)
	if e != nil {
		w.WriteHeader(401)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == "GET" {
		_ = json.NewEncoder(w).Encode(map[string]string{"publicKey": p.data.Public})
		return
	}
	if r.Method != "POST" && r.Method != "DELETE" {
		w.WriteHeader(405)
		return
	}
	var sub wp.Subscription
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&sub) != nil || !validSubscription(sub) {
		w.WriteHeader(400)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	ds := p.data.Devices
	for k, d := range ds {
		exp, e := time.Parse(time.RFC3339, d.Expiry)
		if e != nil || time.Now().After(exp) {
			delete(ds, k)
		}
	}
	old, exists := ds[sub.Endpoint]
	if exists && old.Sub.Keys != sub.Keys {
		w.WriteHeader(409)
		return
	}
	if r.Method == "DELETE" {
		if !exists || old.User != a.Human.ID {
			w.WriteHeader(204)
			return
		}
		delete(ds, sub.Endpoint)
	} else {
		d := device{a.Human.ID, now.Session.ID, now.Session.ExpiresAt, sub}
		if exists && old == d {
			w.WriteHeader(204)
			return
		}
		count := 0
		for _, it := range ds {
			if it.User == d.User {
				count++
			}
		}
		if !exists && count >= 12 {
			w.WriteHeader(429)
			return
		}
		ds[sub.Endpoint] = d
	}
	if p.persist() != nil {
		if exists {
			ds[sub.Endpoint] = old
		} else {
			delete(ds, sub.Endpoint)
		}
		w.WriteHeader(503)
		return
	}
	w.WriteHeader(204)
}

func (p *pushHub) enqueue(m board.Message) {
	if p == nil || len(m.Recipients)+len(m.Mentions) == 0 {
		return
	}
	// No chat content is queued or sent.
	select {
	case p.jobs <- board.Message{ID: m.ID, Private: m.Private, BoardID: m.BoardID, SenderID: m.SenderID, Recipients: m.Recipients, Mentions: m.Mentions, To: m.To}:
	default:
	}
}

func (p *pushHub) deliver(ctx context.Context, m board.Message) {
	p.mu.Lock()
	list := make([]device, 0, len(p.data.Devices))
	for _, d := range p.data.Devices {
		list = append(list, d)
	}
	p.mu.Unlock()
	for _, d := range list {
		if !p.svc.PushEligible(ctx, d.Session, d.User, m) {
			continue
		}
		p.mu.Lock()
		current := p.data.Devices[d.Sub.Endpoint] == d
		p.mu.Unlock()
		if !current {
			continue
		}
		resp, e := wp.SendNotificationWithContext(ctx, []byte("direct"), &d.Sub, &wp.Options{VAPIDPrivateKey: p.data.Private, VAPIDPublicKey: p.data.Public, Subscriber: p.origin, TTL: 120, Urgency: wp.UrgencyHigh, HTTPClient: p.client})
		if e != nil {
			continue
		}
		_ = resp.Body.Close()
		if resp.StatusCode == 404 || resp.StatusCode == 410 {
			p.mu.Lock()
			if p.data.Devices[d.Sub.Endpoint] == d {
				delete(p.data.Devices, d.Sub.Endpoint)
				// Stop sending now. The next registry update retries persistence.
				_ = p.persist()
			}
			p.mu.Unlock()
		}
	}
}
