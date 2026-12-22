package plexbridge

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"sync"
	"time"

	"novastream/internal/jellyfinbridge"
)

// Apps ask for a transient token (GET /security/token?type=delegation&scope=all) and put it into
// URLs they hand on: to a player, a cast device, an image loader. It stands for the profile that
// asked, for a while, and is not kept across restarts, as with Plex.

// transientLife is how long a transient token is good for.
const transientLife = 48 * time.Hour

type transients struct {
	mu  sync.Mutex
	all map[string]transient
}

type transient struct {
	caller jellyfinbridge.Caller
	until  time.Time
}

// issue makes a token for a caller.
func (t *transients) issue(c jellyfinbridge.Caller, now time.Time) string {
	b := make([]byte, 16)
	rand.Read(b)
	h := hex.EncodeToString(b)
	token := "transient-" + h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.all == nil {
		t.all = map[string]transient{}
	}
	for k, v := range t.all {
		if now.After(v.until) {
			delete(t.all, k)
		}
	}
	c.Session.ExpiresAt = now.Add(transientLife)
	t.all[token] = transient{caller: c, until: now.Add(transientLife)}
	return token
}

// find returns the caller a token stands for.
func (t *transients) find(token string, now time.Time) (jellyfinbridge.Caller, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	v, ok := t.all[token]
	if !ok || now.After(v.until) {
		return jellyfinbridge.Caller{}, false
	}
	return v.caller, true
}

func (s *Server) handleSecurityToken(w http.ResponseWriter, r *http.Request) {
	c, _ := r.Context().Value(callerKey{}).(jellyfinbridge.Caller)
	reply(w, r, container().set("size", 0).set("token", s.tokens.issue(c, time.Now())))
}

// fromTransient accepts a transient token, for the profile behind it and the device that uses it.
func (s *Server) fromTransient(r *http.Request) (jellyfinbridge.Caller, bool) {
	c, ok := s.tokens.find(param(r, "X-Plex-Token"), time.Now())
	if !ok {
		return c, false
	}
	profile, ok := s.profile(c.Profile.ID)
	if !ok || profile.AccountID != c.Session.AccountID {
		return jellyfinbridge.Caller{}, false
	}
	c.Profile = profile
	c.Client, c.Device, c.DeviceID, c.Version = param(r, "X-Plex-Product"), param(r, "X-Plex-Device-Name"), param(r, "X-Plex-Client-Identifier"), param(r, "X-Plex-Version")
	if c.Device == "" {
		c.Device = param(r, "X-Plex-Device")
	}
	return c, true
}
