package plexbridge

import (
	"context"
	"errors"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"novastream/internal/jellyfinbridge"
	"novastream/models"
)

// Who a request comes from, and which profile it may use.

type callerKey struct{}

// who returns the client of an authenticated request. The core lists a file
// that holds several episodes once per episode for it, as Plex does, and its
// live recordings begin with the source's DVR window, as far as it reaches.
func who(r *http.Request) jellyfinbridge.Caller {
	c, _ := r.Context().Value(callerKey{}).(jellyfinbridge.Caller)
	c.OneItemPerEpisode, c.LiveBacklog, c.TimersOwnRule = true, true, true
	return c
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, known := r.Context().Value(callerKey{}).(jellyfinbridge.Caller); known {
			next(w, r) // the bridge asks itself (uriItems)
			return
		}
		c, code := s.identify(r)
		if code != 0 {
			fail(w, code)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, c)))
	}
}

// authenticate finds the profile behind a request.
func (s *Server) authenticate(r *http.Request) (jellyfinbridge.Caller, bool) {
	c, code := s.identify(r)
	return c, code == 0
}

// identify finds the profile behind a request: by a token from plex.tv, by a
// token of the bridge or a transient one, or, without one, the profile set
// for local networks.
// It returns the status to refuse with, or 0.
func (s *Server) identify(r *http.Request) (jellyfinbridge.Caller, int) {
	if c, ok := s.fromTransient(r); ok {
		return c, 0
	}
	c, ok, _ := s.fromPlexTV(r, false)
	if ok {
		return c, 0
	}
	c, ok = s.fromBridge(r)
	if ok {
		return c, 0
	}
	c, ok, offline := s.fromPlexTV(r, true)
	if ok {
		return c, 0
	}
	if offline {
		return c, http.StatusServiceUnavailable
	}
	return c, http.StatusUnauthorized
}

// fromPlexTV accepts the tokens plex.tv gives to the owner and the people
// the server is shared with; only with ask is plex.tv asked about a new one.
// offline is set when plex.tv would have to be asked and cannot be.
func (s *Server) fromPlexTV(r *http.Request, ask bool) (c jellyfinbridge.Caller, ok, offline bool) {
	token := param(r, "X-Plex-Token")
	if token == "" || s.link == nil {
		return c, false, false
	}
	m, err := s.link.known(token)
	if ask && errors.Is(err, errUnknown) {
		m, err = s.link.member(r.Context(), token, clientHost(r))
	}
	if err != nil {
		return c, false, errors.Is(err, errOffline)
	}
	c, ok = s.callerFor(m)
	if !ok {
		return c, false, false
	}
	c.Client, c.Device, c.DeviceID, c.Version = param(r, "X-Plex-Product"), param(r, "X-Plex-Device-Name"), param(r, "X-Plex-Client-Identifier"), param(r, "X-Plex-Version")
	if c.Device == "" {
		c.Device = param(r, "X-Plex-Device")
	}
	return c, true, false
}

// profile returns the profile with this ID if it may be used now: its account
// is there and has not expired, and a server of one's own knows no other.
// Profiles from before there were accounts have none, which is no reason to
// refuse them.
func (s *Server) profile(id string) (models.User, bool) {
	p, ok := s.deps.Users.Get(id)
	if !ok || s.only != nil && (p.ID != s.only.profile || p.AccountID != s.only.account) {
		return models.User{}, false
	}
	if a := s.deps.Accounts; a != nil {
		_, there := a.Get(p.AccountID)
		if a.IsExpired(p.AccountID) || !there && p.AccountID != "" && p.AccountID != models.DefaultAccountID {
			return models.User{}, false
		}
	}
	return p, true
}

// refused lists the profiles the settings name that may not be used.
func (s *Server) refused() []string {
	cfg, out := s.settings(), []string{}
	for _, id := range append(slices.Collect(maps.Values(cfg.Profiles)), cfg.LocalProfileID) {
		if _, ok := s.profile(id); !ok && id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// callerFor is the profile set for a Plex user. A server of one's own lets in
// its owner only: not the people it is shared with, nor their Plex Home.
func (s *Server) callerFor(m linkMember) (jellyfinbridge.Caller, bool) {
	var id string
	if s.only == nil {
		id = s.settings().Profiles[strconv.FormatInt(m.ID, 10)]
	} else if m.ID != 0 && m.ID == s.link.ownerID() {
		id = s.only.profile
	}
	if id == "" {
		return jellyfinbridge.Caller{}, false
	}
	profile, ok := s.profile(id)
	if !ok {
		return jellyfinbridge.Caller{}, false
	}
	return jellyfinbridge.Caller{Profile: profile, Session: models.Session{AccountID: profile.AccountID, Scope: models.SessionScopePlex, ScopeResource: profile.ID, ExpiresAt: time.Now().Add(time.Hour)}}, true
}

// fromBridge accepts the bridge's own tokens and, without a token, the
// profile set for local networks (on the main server only).
func (s *Server) fromBridge(r *http.Request) (jellyfinbridge.Caller, bool) {
	c := jellyfinbridge.Caller{
		Client: param(r, "X-Plex-Product"), Device: param(r, "X-Plex-Device-Name"),
		DeviceID: param(r, "X-Plex-Client-Identifier"), Version: param(r, "X-Plex-Version"),
	}
	if c.Device == "" {
		c.Device = param(r, "X-Plex-Device")
	}
	if token := param(r, "X-Plex-Token"); token != "" {
		session, err := s.deps.Sessions.ValidateScoped(token, models.SessionScopePlex)
		if err != nil {
			return c, false
		}
		profile, ok := s.profile(session.ScopeResource)
		if !ok || !s.deps.Users.BelongsToAccount(profile.ID, session.AccountID) {
			return c, false
		}
		c.Session, c.Profile = session, profile
		return c, true
	}
	cfg := s.settings()
	if s.only != nil || cfg.LocalProfileID == "" || !fromNetwork(r, cfg.LocalNetworks) {
		return c, false
	}
	profile, ok := s.profile(cfg.LocalProfileID)
	if !ok {
		return c, false
	}
	c.Profile = profile
	c.Session = models.Session{AccountID: profile.AccountID, Scope: models.SessionScopePlex, ScopeResource: profile.ID, ExpiresAt: time.Now().Add(24 * time.Hour)}
	return c, true
}

// clientHost is the address a request came from.
func clientHost(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// fromNetwork reports whether a request comes straight from one of the
// networks. A forwarded one does not: the address is then only the proxy's.
func fromNetwork(r *http.Request, networks []string) bool {
	if r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Forwarded") != "" || r.Header.Get("X-Real-Ip") != "" {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, n := range networks {
		n = strings.TrimSpace(n)
		if _, network, err := net.ParseCIDR(n); err == nil && network.Contains(ip) {
			return true
		}
		if one := net.ParseIP(n); one != nil && one.Equal(ip) {
			return true
		}
	}
	return false
}
