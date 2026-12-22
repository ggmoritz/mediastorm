// Package plexbridge makes mediastorm look like a Plex Media Server, so that
// Plex apps can browse and play a mediastorm profile.
//
// It is a translator: it speaks Plex to the client (XML or JSON, numeric ids,
// hubs, decisions, timelines) and asks the Jellyfin bridge in-process for
// everything behind it (libraries, access rules, playback, watch state). Both
// bridges therefore show the same libraries and share every fix.
package plexbridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"

	"novastream/config"
	"novastream/internal/jellyfinbridge"
	"novastream/models"
)

// Version is the server version reported to clients, which switch features by
// it: the release the bridge is compared with. Change it only together with
// the reference.
const Version = "1.43.6.11212-fa660d0cd"

// Core is the Jellyfin bridge (jellyfinbridge.Controller).
type Core interface {
	ServeAs(http.ResponseWriter, *http.Request, jellyfinbridge.Caller)
}

// SessionService checks the bridge's own tokens.
type SessionService interface {
	ValidateScoped(token, scope string) (models.Session, error)
}

// UserService finds profiles.
type UserService interface {
	Get(id string) (models.User, bool)
	ListAll() []models.User
	BelongsToAccount(profileID, accountID string) bool
}

// AccountService tells whether an account may still sign in.
type AccountService interface {
	IsExpired(id string) bool
}

// Deps wires the bridge to mediastorm.
type Deps struct {
	CacheDir string
	Core     Core
	Sessions SessionService
	Users    UserService
	Accounts AccountService
	// Settings returns the current settings, so that most changes apply
	// without a restart.
	Settings func() (config.PlexBridgeSettings, error)
	// FFmpeg is the program that repacks segments for DASH ("": from PATH).
	FFmpeg func() string
	// Converts reports whether mediastorm can convert files (nil: it can).
	Converts func() bool
	// PlexTV replaces plex.tv and its other hosts with one base URL, for
	// tests; "" is the real service.
	PlexTV string
}

// Server is the Plex-compatible HTTP listener.
type Server struct {
	deps      Deps
	cfg       config.PlexBridgeSettings
	machineID string
	ids       *idTable
	store     *store
	plays     *plays
	queues    *queues
	events    *events
	lives     *lives
	link      *link
	tokens    transients
	logoKey   []byte
	started   time.Time
	handler   http.Handler

	mu      sync.Mutex
	booking sync.Map      // profile -> *sync.Mutex, held while it plans a recording
	quit    chan struct{} // closed when the server stops
	quits   sync.Once
	httpSrv *http.Server
}

// New builds a server; machineID is its permanent identity (EnsureMachineID).
func New(deps Deps, cfg config.PlexBridgeSettings, machineID string) *Server {
	file := func(name string) string {
		if deps.CacheDir == "" {
			return ""
		}
		return filepath.Join(deps.CacheDir, "plex_bridge", name)
	}
	s := &Server{deps: deps, cfg: cfg, machineID: machineID, ids: newIDTable(file("ids.json")), store: newStore(file("choices.json")),
		plays: newPlays(), queues: newQueues(), events: newEvents(), lives: newLives(), started: time.Now(), quit: make(chan struct{})}
	s.lives.ended = func(l *live) { s.grabActivity(l, "ended") }
	dir := file("")
	s.link, s.logoKey = newLink(s, deps.PlexTV, dir), logoKey(dir)
	r := mux.NewRouter()
	r.UseEncodedPath()
	r.SkipClean(true)
	s.routes(r)
	miss := func(w http.ResponseWriter, r *http.Request) {
		log.Printf("[plex-bridge] unhandled %s %q", r.Method, r.URL.Path)
		fail(w, http.StatusNotFound)
	}
	r.NotFoundHandler = http.HandlerFunc(miss)
	r.MethodNotAllowedHandler = http.HandlerFunc(miss)
	s.handler = s.front(r)
	return s
}

// EnsureMachineID returns the permanent machineIdentifier, made on first use.
// Clients know a server by it.
func EnsureMachineID(cacheDir string) (string, error) {
	path := filepath.Join(cacheDir, "plex_bridge", "machine_id")
	if raw, err := os.ReadFile(path); err == nil {
		if id := strings.TrimSpace(string(raw)); len(id) == 40 {
			return id, nil
		}
	}
	buf := make([]byte, 20)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	id := hex.EncodeToString(buf)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return id, err
	}
	return id, os.WriteFile(path, []byte(id+"\n"), 0o600)
}

// Handler is the root handler (for tests).
func (s *Server) Handler() http.Handler { return s.handler }

// Start listens; serving continues in the background.
func (s *Server) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	addr := net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.port()))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("plex bridge listen on %s: %w", addr, err)
	}
	s.httpSrv = &http.Server{Handler: s.handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
	srv := s.httpSrv
	// HTTP and TLS (plex.direct) share the port, as on a Plex server.
	both := newSniffListener(ln, s.link.cert.Load)
	go func() {
		if err := srv.Serve(both); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("[plex-bridge] server error: %v", err)
		}
	}()
	log.Printf("[plex-bridge] listening on %s (machine id %s)", addr, s.machineID)
	s.link.start()
	return nil
}

func (s *Server) port() int {
	if s.cfg.Port > 0 {
		return s.cfg.Port
	}
	return config.DefaultPlexBridgePort
}

// Shutdown stops listening and stores what is not stored yet.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.quits.Do(func() { close(s.quit) }) // apps' notification sockets end with it
	s.link.stop()
	var err error
	if s.httpSrv != nil {
		short, cancel := context.WithTimeout(ctx, 5*time.Second)
		if err = s.httpSrv.Shutdown(short); err != nil {
			_ = s.httpSrv.Close()
		}
		cancel()
	}
	s.ids.close()
	return err
}

func (s *Server) settings() config.PlexBridgeSettings {
	if s.deps.Settings != nil {
		if cur, err := s.deps.Settings(); err == nil {
			return cur
		}
	}
	return s.cfg
}

func (s *Server) name() string {
	if n := strings.TrimSpace(s.settings().ServerName); n != "" {
		return n
	}
	return "mediastorm"
}

// front does what every answer needs: the protocol header, CORS and preflight.
func (s *Server) front(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Plex-Protocol", "1.0")
		h.Set("Cache-Control", "no-cache")
		if origin := r.Header.Get("Origin"); origin != "" {
			h.Set("Access-Control-Allow-Origin", origin)
			h.Add("Vary", "Origin, X-Plex-Token")
			h.Set("Access-Control-Expose-Headers", "Location, Date, X-Plex-Container-Start, X-Plex-Container-Total-Size")
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				h.Set("Access-Control-Allow-Methods", "POST, GET, OPTIONS, DELETE, PUT, HEAD, PATCH")
				if ask := r.Header.Get("Access-Control-Request-Headers"); ask != "" {
					h.Set("Access-Control-Allow-Headers", ask)
				}
				h.Set("Access-Control-Max-Age", "1209600")
				h.Set("Content-Type", "text/plain")
				w.WriteHeader(http.StatusOK)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// param reads an X-Plex-* value, which may come as header or in the query, in
// any case; the header wins. Other parameters are read from the query only.
func param(r *http.Request, name string) string {
	if strings.HasPrefix(name, "X-Plex-") {
		if v := r.Header.Get(name); v != "" {
			return v
		}
	}
	q := r.URL.Query()
	if v := q.Get(name); v != "" {
		return v
	}
	for k, v := range q {
		if strings.EqualFold(k, name) && len(v) > 0 {
			return v[0]
		}
	}
	return ""
}

func intParam(r *http.Request, name string, def int) int {
	if n, err := strconv.Atoi(param(r, name)); err == nil {
		return n
	}
	return def
}

func flag(r *http.Request, name string) bool {
	v := param(r, name)
	return v == "1" || strings.EqualFold(v, "true")
}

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

// callerFor is the profile set for a Plex user.
func (s *Server) callerFor(m linkMember) (jellyfinbridge.Caller, bool) {
	id := s.settings().Profiles[strconv.FormatInt(m.ID, 10)]
	if id == "" {
		return jellyfinbridge.Caller{}, false
	}
	profile, ok := s.deps.Users.Get(id)
	if !ok || s.deps.Accounts != nil && s.deps.Accounts.IsExpired(profile.AccountID) {
		return jellyfinbridge.Caller{}, false
	}
	return jellyfinbridge.Caller{Profile: profile, Session: models.Session{AccountID: profile.AccountID, Scope: models.SessionScopePlex, ScopeResource: profile.ID, ExpiresAt: time.Now().Add(time.Hour)}}, true
}

// fromBridge accepts the bridge's own tokens and, without a token, the
// profile set for local networks.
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
		if err != nil || s.deps.Accounts != nil && s.deps.Accounts.IsExpired(session.AccountID) {
			return c, false
		}
		profile, ok := s.deps.Users.Get(session.ScopeResource)
		if !ok || !s.deps.Users.BelongsToAccount(profile.ID, session.AccountID) {
			return c, false
		}
		c.Session, c.Profile = session, profile
		return c, true
	}
	cfg := s.settings()
	if cfg.LocalProfileID == "" || !fromNetwork(r, cfg.LocalNetworks) {
		return c, false
	}
	profile, ok := s.deps.Users.Get(cfg.LocalProfileID)
	if !ok || s.deps.Accounts != nil && s.deps.Accounts.IsExpired(profile.AccountID) {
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

// coreError is a refusal by the core.
type coreError int

func (e coreError) Error() string { return "core: " + http.StatusText(int(e)) }

// core asks the Jellyfin bridge; out may be nil.
func (s *Server) core(r *http.Request, method, path string, q url.Values, body, out any) error {
	rec := httptest.NewRecorder()
	s.deps.Core.ServeAs(rec, s.coreRequest(r, method, path, q, body), who(r))
	if rec.Code >= 400 {
		return coreError(rec.Code)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		return fmt.Errorf("core %s: %w", path, err)
	}
	return nil
}

func (s *Server) coreRequest(r *http.Request, method, path string, q url.Values, body any) *http.Request {
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	req := httptest.NewRequest(method, path, reader).WithContext(r.Context())
	req.RemoteAddr = r.RemoteAddr
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, h := range []string{"Range", "If-Range", "If-None-Match", "If-Modified-Since", "User-Agent"} {
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	return req
}

// pass streams a core answer to the client unchanged.
func (s *Server) pass(w http.ResponseWriter, r *http.Request, path string, q url.Values) {
	s.deps.Core.ServeAs(w, s.coreRequest(r, r.Method, path, q, nil), who(r))
}

// failWith turns a core error into an answer.
func failWith(w http.ResponseWriter, err error) {
	var ce coreError
	if errors.As(err, &ce) && (ce == http.StatusNotFound || ce == http.StatusForbidden || ce == http.StatusBadRequest || ce == http.StatusConflict) {
		fail(w, int(ce))
		return
	}
	log.Printf("[plex-bridge] %v", err)
	fail(w, http.StatusServiceUnavailable)
}
