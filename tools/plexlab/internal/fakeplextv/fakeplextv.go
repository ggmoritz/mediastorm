// Package fakeplextv is an offline stand-in for the parts of plex.tv a server
// and its apps need: sign-in by PIN, claiming, publishing, certificates,
// presence, users. It is written from descriptions of the protocol and has not
// been compared with the real service yet; it is strict where the real one is
// known to be, so that a mistake shows here and not there.
//
// One handler answers for all host names (plex.tv, servers.plex.tv,
// clients.plex.tv, ...). Everything below /_lab/ is for tests only.
package fakeplextv

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// User is an account. One Plex Home has an owner and a managed child, another
// one two people; the friend and the loner have none. What the owner has is
// shared with the friend, what "mum" has with the owner.
type User struct {
	ID         int64
	UUID       string
	Name       string
	Token      string // account token
	Home       int64  // the account that runs the user's Plex Home, 0 for none
	Restricted bool
	PlexPass   bool
	Sections   []string // shared library keys; nil means all
	SharedWith []int64  // accounts that may use this one's servers
}

func (u *User) admin() bool { return u.Home == u.ID }

// sees tells whether an account may use the servers of another.
func (u *User) sees(owner *User) bool {
	return u == owner || u.Home != 0 && u.Home == owner.Home || slices.Contains(owner.SharedWith, u.ID)
}

type pin struct {
	id      int64
	code    string
	client  string
	token   string
	expires time.Time
}

type device struct {
	id                                                int64
	ident, name, product, version, platform, provides string
	token                                             string
	owner                                             *User
	connections                                       []string
	https                                             bool
	seen                                              time.Time
	hash                                              string
	csrAt                                             time.Time
	cert                                              []byte
	streams                                           map[chan string]bool
	// access holds the token each account has for this server; it is worth
	// nothing at another one.
	access map[int64]string
	// listed: the server has sent servers.xml. Until then plex.tv refuses
	// its token for the list of users (seen 2026-12-18).
	listed bool
}

type failure struct {
	Path   string `json:"path"` // prefix
	Method string `json:"method"`
	Status int    `json:"status"`
	Code   int    `json:"code"`
	Count  int    `json:"count"` // 0 means until reset
	Delay  int    `json:"delayMs"`
}

// Server is the whole service.
type Server struct {
	mu       sync.Mutex
	users    []*User
	pins     map[int64]*pin
	claims   map[string]*User
	devices  map[string]*device
	fail     []*failure
	unknown  map[string]int
	next     int64
	ca       *authority
	PubHost  string // host:port apps and servers reach this service at
	CSRLimit time.Duration
	mux      *http.ServeMux
}

func random(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// accessOf returns an account's token for the server.
func (d *device) accessOf(u *User) string {
	if u == d.owner {
		return d.token
	}
	if d.access == nil {
		d.access = map[int64]string{}
	}
	if d.access[u.ID] == "" {
		d.access[u.ID] = "access-" + random(8)
	}
	return d.access[u.ID]
}

// New starts a service with the lab's accounts and no server.
func New() (*Server, error) {
	ca, err := newAuthority()
	if err != nil {
		return nil, err
	}
	s := &Server{ca: ca, CSRLimit: 24 * time.Hour}
	s.reset()
	s.routes()
	return s, nil
}

func (s *Server) reset() {
	s.users = []*User{
		{ID: 1001, UUID: "aaaaaaaaaaaa1001", Name: "labowner", Home: 1001, PlexPass: true, SharedWith: []int64{1003}},
		{ID: 1002, UUID: "aaaaaaaaaaaa1002", Name: "labchild", Home: 1001, Restricted: true, Sections: []string{"1"}},
		{ID: 1003, UUID: "aaaaaaaaaaaa1003", Name: "labfriend", Sections: []string{"1", "2"}},
		{ID: 1004, UUID: "aaaaaaaaaaaa1004", Name: "labmum", Home: 1004, SharedWith: []int64{1001}},
		{ID: 1005, UUID: "aaaaaaaaaaaa1005", Name: "labdad", Home: 1004},
		{ID: 1006, UUID: "aaaaaaaaaaaa1006", Name: "labloner"},
	}
	for _, u := range s.users {
		u.Token = "acct-" + random(8)
	}
	s.pins, s.claims, s.devices, s.unknown = map[int64]*pin{}, map[string]*User{}, map[string]*device{}, map[string]int{}
	s.fail, s.next = nil, 5000
}

// CA is the test authority's certificate (PEM), for the clients' trust store.
func (s *Server) CA() []byte { return s.ca.pem }

func token(r *http.Request) string {
	if t := r.Header.Get("X-Plex-Token"); t != "" {
		return t
	}
	q := r.URL.Query()
	if t := q.Get("X-Plex-Token"); t != "" {
		return t
	}
	return q.Get("auth_token")
}

func param(r *http.Request, k string) string {
	if v := r.Header.Get(k); v != "" {
		return v
	}
	return r.URL.Query().Get(k)
}

// user resolves an account token, a user's access token or a server token.
func (s *Server) user(t string) (*User, *device) {
	if t == "" {
		return nil, nil
	}
	for _, u := range s.users {
		if u.Token == t {
			return u, nil
		}
	}
	for _, d := range s.devices {
		if d.token == t && d.owner != nil {
			return d.owner, d
		}
		for _, u := range s.users {
			if d.access[u.ID] == t {
				return u, nil
			}
		}
	}
	return nil, nil
}

func apiError(w http.ResponseWriter, r *http.Request, status, code int, msg string) {
	if strings.Contains(r.Header.Get("Accept"), "json") {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]any{"errors": []any{map[string]any{"code": code, "message": msg, "status": status}}})
		return
	}
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><errors><error code="%d" message="%s" status="%d"/></errors>`, code, esc(msg), status)
}

func esc(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeXML(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+"\n"+body)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	if o := r.Header.Get("Origin"); o != "" {
		h.Set("Access-Control-Allow-Origin", o)
		h.Set("Access-Control-Allow-Credentials", "true")
		h.Set("Vary", "Origin")
	}
	if r.Method == http.MethodOptions {
		h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		h.Set("Access-Control-Allow-Headers", r.Header.Get("Access-Control-Request-Headers"))
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/_lab/") && s.failed(w, r) {
		return
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) failed(w http.ResponseWriter, r *http.Request) bool {
	s.mu.Lock()
	var hit *failure
	for i, f := range s.fail {
		if strings.HasPrefix(r.URL.Path, f.Path) && (f.Method == "" || f.Method == r.Method) {
			hit = f
			if f.Count > 0 {
				if f.Count--; f.Count == 0 {
					s.fail = append(s.fail[:i:i], s.fail[i+1:]...)
				}
			}
			break
		}
	}
	s.mu.Unlock()
	if hit == nil {
		return false
	}
	time.Sleep(time.Duration(hit.Delay) * time.Millisecond)
	if hit.Status == 0 { // drop the connection
		if hj, ok := w.(http.Hijacker); ok {
			if c, _, err := hj.Hijack(); err == nil {
				c.Close()
			}
		}
		return true
	}
	apiError(w, r, hit.Status, hit.Code, "injected failure")
	return true
}

// locked runs a handler with the state locked and the caller identified.
func (s *Server) locked(auth bool, f func(w http.ResponseWriter, r *http.Request, u *User, d *device)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		u, d := s.user(token(r))
		if auth && u == nil {
			apiError(w, r, http.StatusUnauthorized, 1001, "User could not be authenticated")
			return
		}
		f(w, r, u, d)
	}
}

func (s *Server) routes() {
	m := http.NewServeMux()
	s.mux = m
	m.HandleFunc("POST /api/v2/pins", s.locked(false, s.createPin))
	m.HandleFunc("GET /api/v2/pins/{id}", s.locked(false, s.getPin))
	m.HandleFunc("GET /api/v2/user", s.locked(true, s.account))
	m.HandleFunc("GET /api/v2/features", s.locked(false, func(w http.ResponseWriter, r *http.Request, u *User, _ *device) { writeJSON(w, 200, []any{}) }))
	m.HandleFunc("GET /api/claim/token.json", s.locked(true, s.claimToken))
	m.HandleFunc("POST /api/claim/exchange", s.locked(false, s.claimExchange))
	m.HandleFunc("PUT /devices/{id}", s.locked(true, s.publish))
	m.HandleFunc("GET /devices.xml", s.locked(true, s.listDevices))
	m.HandleFunc("DELETE /devices/{file}", s.locked(true, s.deleteDevice))
	m.HandleFunc("POST /servers.xml", s.locked(true, s.serversXML))
	m.HandleFunc("PUT /api/servers/{id}/connectivity", s.locked(true, s.connectivity))
	m.HandleFunc("GET /services/pubsub/servers", s.locked(true, func(w http.ResponseWriter, r *http.Request, _ *User, _ *device) {
		host := s.PubHost
		if host == "" {
			host = r.Host
		}
		writeXML(w, `<Servers><Server host="`+esc(host)+`" region="lab"/></Servers>`)
	}))
	m.HandleFunc("GET /sub/eventsource/{user}/{machine}", s.eventsource)
	m.HandleFunc("GET /api/v2/resources", s.locked(true, s.resources))
	m.HandleFunc("GET /api/v2/server/access_tokens", s.locked(true, s.accessTokens))
	m.HandleFunc("GET /api/servers/{id}/shared_servers", s.locked(true, s.sharedServers))
	m.HandleFunc("GET /api/v2/server/users", s.locked(true, s.serverUsers))
	m.HandleFunc("GET /api/v2/server/users/subscriptions", s.locked(true, s.serverUsers))
	m.HandleFunc("GET /api/v2/server/users/services", s.locked(true, func(w http.ResponseWriter, r *http.Request, _ *User, _ *device) { writeXML(w, `<users/>`) }))
	m.HandleFunc("GET /api/users", s.locked(true, s.serverUsers))
	m.HandleFunc("GET /api/home/users", s.locked(true, s.homeUsers))
	m.HandleFunc("GET /api/v2/home/users", s.locked(true, s.homeUsers))
	m.HandleFunc("POST /api/home/users/{id}/switch", s.locked(true, s.switchUser))
	m.HandleFunc("POST /api/v2/home/users/{id}/switch", s.locked(true, s.switchUser))
	m.HandleFunc("GET /api/v2/devices/{id}/certificate/subject", s.locked(true, s.certSubject))
	m.HandleFunc("PUT /api/v2/devices/{id}/certificate/csr", s.locked(true, s.certCSR))
	m.HandleFunc("GET /api/v2/devices/{id}/certificate/download", s.locked(true, s.certDownload))
	// Asked by Plex Web 4.162 at start; empty answers satisfy it.
	m.HandleFunc("GET /api/v2/home", s.locked(true, s.homeUsers))
	for path, body := range map[string]string{
		"/api/announcements": "xml", "/api/invites/requests": "xml", "/media/providers": "xml", "/pms/social/networks": "xml",
		"/api/v2/companions": "[]", "/api/v2/user/settings/opt_outs": "{}", "/api/v2/user/consent": "{}",
		// Plex Web hangs in an endless loop without "metrics".
		"/api/v2/user/privacy":                     `{"optOutPlayback":true,"optOutLibraryStats":true,"domain":"analytics.lab.test","baseUrl":"https://analytics.lab.test","metrics":[]}`,
		"/api/v2/consents/data_licensing_consents": "{}", "/api/v2/geoip": `{"code":"DE","european_union_member":true,"continent_code":"EU","country":"Germany"}`, "/monitoring/health": "{}", "/rooms": `{"rooms":[]}`,
		"/api/v2/shared_servers/invites/received/pending": "[]", "/api/v2/shared_sources/invites/received/pending": "[]",
		"/api/v2/shared_servers/owned/accepted": "[]", "/api/v2/shared_servers/received/accepted": "[]", "/api/v2/shared_sources/owned": "[]", "/api/v2/shared_sources/received": "[]",
		"/api/v2/user/view_state_sync": `{"consent":false}`,
	} {
		m.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			if body == "xml" {
				writeXML(w, `<MediaContainer size="0"/>`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, body)
		})
	}
	m.HandleFunc("GET /_lab/state", s.labState)
	m.HandleFunc("GET /_lab/ca.pem", func(w http.ResponseWriter, r *http.Request) { w.Write(s.ca.pem) })
	m.HandleFunc("GET /_lab/certificate", s.labCertificate)
	m.HandleFunc("POST /_lab/{action}", s.labAction)
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.unknown[r.Method+" "+r.Host+r.URL.Path]++
		s.mu.Unlock()
		apiError(w, r, http.StatusNotFound, 1020, "Not found")
	})
}

func (s *Server) id() int64 { s.next++; return s.next }

// ---- sign-in and claim

func (p *pin) json() map[string]any {
	var tok any
	if p.token != "" {
		tok = p.token
	}
	return map[string]any{"id": p.id, "code": p.code, "product": "lab", "trusted": false, "clientIdentifier": p.client, "expiresIn": int(time.Until(p.expires).Seconds()), "createdAt": p.expires.Add(-30 * time.Minute).UTC().Format(time.RFC3339), "expiresAt": p.expires.UTC().Format(time.RFC3339), "authToken": tok, "newRegistration": nil}
}

func (s *Server) createPin(w http.ResponseWriter, r *http.Request, _ *User, _ *device) {
	r.ParseForm()
	client := param(r, "X-Plex-Client-Identifier")
	if client == "" || param(r, "X-Plex-Product") == "" {
		apiError(w, r, http.StatusBadRequest, 1000, "X-Plex-Client-Identifier is missing")
		return
	}
	p := &pin{id: s.id(), code: random(12), client: client, expires: time.Now().Add(30 * time.Minute)}
	if r.FormValue("strong") != "true" {
		p.code = strings.ToUpper(random(2))
	}
	s.pins[p.id] = p
	writeJSON(w, http.StatusCreated, p.json())
}

func (s *Server) getPin(w http.ResponseWriter, r *http.Request, _ *User, _ *device) {
	id, _ := strconv.ParseInt(strings.TrimSuffix(r.PathValue("id"), ".json"), 10, 64)
	p := s.pins[id]
	// Only the app that asked for the PIN may see the token.
	if p == nil || time.Now().After(p.expires) || p.client != param(r, "X-Plex-Client-Identifier") {
		apiError(w, r, http.StatusNotFound, 1020, "Code not found or expired")
		return
	}
	writeJSON(w, 200, p.json())
}

func (s *Server) account(w http.ResponseWriter, r *http.Request, u *User, _ *device) {
	writeAccount(w, r, http.StatusOK, u, token(r))
}

func writeAccount(w http.ResponseWriter, r *http.Request, code int, u *User, tok string) {
	status, plan, feats := "Inactive", "", []string{}
	if u.PlexPass {
		status, plan, feats = "Active", "lifetime", []string{"pass", "livetv", "dvr", "hardware_transcoding", "home", "sync"}
	}
	if !strings.Contains(r.Header.Get("Accept"), "json") {
		writeXML(w, fmt.Sprintf(`<user id="%d" uuid="%s" username="%s" title="%s" email="%s@example.com" home="%s" homeAdmin="%s" restricted="%s" authToken="%s" authenticationToken="%s"><subscription active="%s" status="%s" plan="%s"/></user>`, u.ID, u.UUID, u.Name, u.Name, u.Name, b01(u.Home != 0), b01(u.admin()), b01(u.Restricted), tok, tok, b01(u.PlexPass), status, plan))
		return
	}
	writeJSON(w, code, map[string]any{
		"id": u.ID, "uuid": u.UUID, "username": u.Name, "title": u.Name, "friendlyName": u.Name, "email": u.Name + "@example.com", "thumb": "", "locale": nil, "confirmed": true, "hasPassword": true, "protected": false,
		"authToken": tok, "home": u.Home != 0, "homeAdmin": u.admin(), "homeSize": 2, "maxHomeSize": 15, "guest": false, "restricted": u.Restricted, "country": "DE", "roles": []string{},
		"subscription": map[string]any{"active": u.PlexPass, "status": status, "plan": plan, "features": feats},
		"profile":      map[string]any{"autoSelectAudio": true, "defaultAudioLanguage": "de", "defaultSubtitleLanguage": "de", "autoSelectSubtitle": 0, "defaultSubtitleAccessibility": 0, "defaultSubtitleForced": 0},
		"entitlements": []string{}, "services": []any{}, "subscriptions": []any{}, "pastSubscriptions": []any{}, "trials": []any{}, "experimentalFeatures": false,
	})
}

func b01(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func (s *Server) claimToken(w http.ResponseWriter, r *http.Request, u *User, d *device) {
	if d != nil {
		apiError(w, r, http.StatusForbidden, 1080, "Not allowed with a server token")
		return
	}
	c := "claim-" + random(10)
	s.claims[c] = u
	writeJSON(w, 200, map[string]any{"token": c})
}

func (s *Server) claimExchange(w http.ResponseWriter, r *http.Request, _ *User, _ *device) {
	c := r.URL.Query().Get("token")
	u := s.claims[c]
	ident := param(r, "X-Plex-Client-Identifier")
	if u == nil || ident == "" || param(r, "X-Plex-Provides") != "server" {
		apiError(w, r, http.StatusUnauthorized, 1001, "Invalid claim token or no server identity")
		return
	}
	delete(s.claims, c) // single use
	if old := s.devices[ident]; old != nil && old.owner != u {
		apiError(w, r, http.StatusUnauthorized, 1001, "The server belongs to another account")
		return
	}
	d := &device{id: s.id(), ident: ident, owner: u, token: "server-" + random(8), hash: random(16), seen: time.Now(), streams: map[chan string]bool{}}
	d.describe(r)
	s.devices[ident] = d
	writeXML(w, fmt.Sprintf(`<user id="%d" username="%s" authToken="%s"><authentication-token>%s</authentication-token></user>`, u.ID, u.Name, d.token, d.token))
}

func (d *device) describe(r *http.Request) {
	for k, p := range map[string]*string{"X-Plex-Device-Name": &d.name, "X-Plex-Product": &d.product, "X-Plex-Version": &d.version, "X-Plex-Platform": &d.platform, "X-Plex-Provides": &d.provides} {
		if v := param(r, k); v != "" {
			*p = v
		}
	}
}

// ---- publishing

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

func (s *Server) publish(w http.ResponseWriter, r *http.Request, u *User, _ *device) {
	body, _ := io.ReadAll(r.Body)
	q, err := url.ParseQuery(string(body))
	if err != nil {
		q = url.Values{}
	}
	for k, v := range r.URL.Query() {
		q[k] = append(q[k], v...)
	}
	d := s.devices[r.PathValue("id")]
	if d == nil || d.owner != u {
		apiError(w, r, http.StatusNotFound, 1020, "Device not found")
		return
	}
	var conns []string
	for _, c := range q["Connection[][uri]"] {
		p, err := url.Parse(c)
		if err != nil || p.Port() == "" || p.Scheme != "http" && p.Scheme != "https" {
			apiError(w, r, http.StatusUnprocessableEntity, 1008, "Invalid connection "+c)
			return
		}
		if ip, err := netip.ParseAddr(p.Hostname()); err == nil && cgnat.Contains(ip) {
			apiError(w, r, http.StatusUnprocessableEntity, 1008, "Connection uri is not allowed: "+c)
			return
		}
		conns = append(conns, c)
	}
	d.describe(r)
	d.connections, d.https, d.seen = conns, q.Get("httpsEnabled") == "1", time.Now()
	w.WriteHeader(http.StatusOK)
}

func (s *Server) serversXML(w http.ResponseWriter, r *http.Request, _ *User, d *device) {
	var doc struct {
		Server struct {
			Port    string `xml:"port,attr"`
			Machine string `xml:"machineIdentifier,attr"`
		} `xml:"Server"`
	}
	b, _ := io.ReadAll(r.Body)
	if err := xml.Unmarshal(b, &doc); err != nil || doc.Server.Port == "" || doc.Server.Port == "0" {
		apiError(w, r, http.StatusUnprocessableEntity, 1008, "Port is missing")
		return
	}
	if d == nil || d.ident != doc.Server.Machine {
		apiError(w, r, http.StatusForbidden, 1080, "Needs the server's own token")
		return
	}
	d.listed = true
	writeXML(w, `<MediaContainer size="0"/>`)
}

func (s *Server) listDevices(w http.ResponseWriter, r *http.Request, u *User, _ *device) {
	var b strings.Builder
	for _, d := range s.sorted() {
		if d.owner == u {
			fmt.Fprintf(&b, `<Device name="%s" product="%s" productVersion="%s" platform="%s" clientIdentifier="%s" id="%d" provides="%s" token="%s">`, esc(d.name), esc(d.product), esc(d.version), esc(d.platform), esc(d.ident), d.id, esc(d.provides), d.token)
			for _, c := range d.connections {
				fmt.Fprintf(&b, `<Connection uri="%s"/>`, esc(c))
			}
			b.WriteString(`</Device>`)
		}
	}
	writeXML(w, `<MediaContainer>`+b.String()+`</MediaContainer>`)
}

func (s *Server) sorted() []*device {
	var l []*device
	for _, d := range s.devices {
		l = append(l, d)
	}
	sort.Slice(l, func(i, j int) bool { return l[i].id < l[j].id })
	return l
}

func (s *Server) deleteDevice(w http.ResponseWriter, r *http.Request, u *User, _ *device) {
	for k, d := range s.devices {
		if strconv.FormatInt(d.id, 10)+".xml" == r.PathValue("file") && d.owner == u {
			delete(s.devices, k)
			return
		}
	}
	apiError(w, r, http.StatusNotFound, 1020, "Device not found")
}

func (s *Server) resources(w http.ResponseWriter, r *http.Request, u *User, _ *device) {
	https := r.URL.Query().Get("includeHttps") == "1"
	out := []any{}
	for _, d := range s.sorted() {
		if d.owner == nil || !u.sees(d.owner) {
			continue
		}
		owned := d.owner == u
		conns := []any{}
		for _, c := range d.connections {
			p, _ := url.Parse(c)
			ip, err := netip.ParseAddr(p.Hostname())
			local := err == nil && ip.IsPrivate()
			add := func(scheme, uri string) {
				port, _ := strconv.Atoi(p.Port())
				conns = append(conns, map[string]any{"protocol": scheme, "address": p.Hostname(), "port": port, "uri": uri, "local": local, "relay": false, "IPv6": err == nil && ip.Is6()})
			}
			if https && d.https && err == nil && ip.Is4() && p.Scheme == "http" {
				add("https", "https://"+strings.ReplaceAll(ip.String(), ".", "-")+"."+d.hash+".plex.direct:"+p.Port())
			}
			add(p.Scheme, c)
		}
		var ownerID, source any
		if !owned {
			ownerID, source = d.owner.ID, d.owner.Name
		}
		out = append(out, map[string]any{
			"name": d.name, "product": d.product, "productVersion": d.version, "platform": d.platform, "platformVersion": "", "device": "PC", "clientIdentifier": d.ident,
			"createdAt": d.seen.UTC().Format(time.RFC3339), "lastSeenAt": d.seen.UTC().Format(time.RFC3339), "provides": "server", "ownerId": ownerID, "sourceTitle": source, "publicAddress": "203.0.113.1", "accessToken": d.accessOf(u),
			"owned": owned, "home": u.Home != 0 && d.owner.Home == u.Home, "synced": false, "relay": false, "presence": len(d.streams) > 0, "httpsRequired": false, "publicAddressMatches": true, "dnsRebindingProtection": false, "natLoopbackSupported": false, "connections": conns,
		})
	}
	writeJSON(w, 200, out)
}

// ---- users

func (s *Server) accessTokens(w http.ResponseWriter, r *http.Request, _ *User, d *device) {
	if d == nil || !d.listed {
		apiError(w, r, http.StatusForbidden, 1080, "A valid server token is required to perform this action")
		return
	}
	var b strings.Builder
	for _, u := range s.users {
		if !u.sees(d.owner) {
			continue
		}
		all := u.Sections == nil
		fmt.Fprintf(&b, `<access_token token="%s" owned="%s" home="%s" allLibraries="%s" allowSync="0"><invited id="%d" uuid="%s" username="%s" title="%s" email="%s@example.com" home="%s" restricted="%s"/>`, d.accessOf(u), b01(u == d.owner), b01(u.Home != 0), b01(all), u.ID, u.UUID, u.Name, u.Name, u.Name, b01(u.Home != 0), b01(u.Restricted))
		for _, k := range u.Sections {
			fmt.Fprintf(&b, `<section key="%s"/>`, k)
		}
		b.WriteString(`</access_token>`)
	}
	writeXML(w, `<access_tokens>`+b.String()+`</access_tokens>`)
}

func (s *Server) sharedServers(w http.ResponseWriter, r *http.Request, u *User, _ *device) {
	d := s.devices[r.PathValue("id")]
	if d == nil || d.owner != u {
		apiError(w, r, http.StatusNotFound, 1020, "Server not found")
		return
	}
	var b strings.Builder
	for _, o := range s.users {
		if o == u || !o.sees(u) {
			continue
		}
		fmt.Fprintf(&b, `<SharedServer id="%d" username="%s" email="%s@example.com" userID="%d" accessToken="%s" name="%s" acceptedAt="1700000000" invitedAt="1700000000" allowSync="0" allLibraries="0" owned="1">`, o.ID+90000, o.Name, o.Name, o.ID, d.accessOf(o), esc(d.name))
		for _, k := range []string{"1", "2"} {
			shared := false
			for _, x := range o.Sections {
				shared = shared || x == k
			}
			fmt.Fprintf(&b, `<Section id="%s" key="%s" shared="%s"/>`, k, k, b01(shared))
		}
		b.WriteString(`</SharedServer>`)
	}
	writeXML(w, `<MediaContainer machineIdentifier="`+esc(d.ident)+`">`+b.String()+`</MediaContainer>`)
}

func (s *Server) serverUsers(w http.ResponseWriter, r *http.Request, me *User, _ *device) {
	var b strings.Builder
	for _, u := range s.users {
		if u != me && u.sees(me) {
			fmt.Fprintf(&b, `<User id="%d" uuid="%s" username="%s" title="%s" email="%s@example.com" home="%s" restricted="%s"><subscription active="%s"/></User>`, u.ID, u.UUID, u.Name, u.Name, u.Name, b01(u.Home != 0), b01(u.Restricted), b01(u.PlexPass))
		}
	}
	writeXML(w, `<MediaContainer>`+b.String()+`</MediaContainer>`)
}

// homeUsers lists the caller's Plex Home; without one, the caller alone (a
// guess, the real answer was not measured).
func (s *Server) homeUsers(w http.ResponseWriter, r *http.Request, me *User, _ *device) {
	users := []any{}
	var b strings.Builder
	for _, u := range s.users {
		if u != me && (u.Home == 0 || u.Home != me.Home) {
			continue
		}
		users = append(users, map[string]any{"id": u.ID, "uuid": u.UUID, "title": u.Name, "username": u.Name, "friendlyName": u.Name, "email": "", "thumb": "", "hasPassword": false, "restricted": u.Restricted, "admin": u.admin(), "guest": false, "protected": false, "restrictionProfile": nil})
		fmt.Fprintf(&b, `<User id="%d" uuid="%s" title="%s" username="%s" admin="%s" restricted="%s" protected="0" guest="0"/>`, u.ID, u.UUID, u.Name, u.Name, b01(u.admin()), b01(u.Restricted))
	}
	if strings.Contains(r.Header.Get("Accept"), "json") {
		writeJSON(w, 200, map[string]any{"id": 1, "name": "lab", "guestUserID": nil, "guestUserUUID": "", "guestEnabled": false, "subscription": true, "users": users})
		return
	}
	writeXML(w, `<MediaContainer>`+b.String()+`</MediaContainer>`)
}

func (s *Server) switchUser(w http.ResponseWriter, r *http.Request, me *User, _ *device) {
	for _, u := range s.users {
		if id := r.PathValue("id"); (u == me || u.Home != 0 && u.Home == me.Home) && (id == strconv.FormatInt(u.ID, 10) || id == u.UUID) {
			writeAccount(w, r, http.StatusCreated, u, u.Token)
			return
		}
	}
	apiError(w, r, http.StatusNotFound, 1020, "User not found")
}

// ---- presence and events

func (s *Server) eventsource(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	u, d := s.user(token(r))
	if d == nil || d.ident != r.PathValue("machine") || strconv.FormatInt(u.ID, 10) != r.PathValue("user") {
		s.mu.Unlock()
		apiError(w, r, http.StatusUnauthorized, 1001, "Wrong server token")
		return
	}
	ch := make(chan string, 16)
	d.streams[ch] = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(d.streams, ch); s.mu.Unlock() }()
	w.Header().Set("Content-Type", "text/event-stream")
	f, _ := w.(http.Flusher)
	f.Flush() // the server counts as present from here on
	for {
		select {
		case m := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", m)
		case <-time.After(20 * time.Second):
			io.WriteString(w, ": -1\n\n")
		case <-r.Context().Done():
			return
		}
		f.Flush()
	}
}

func (d *device) send(msg string) int {
	n := 0
	for ch := range d.streams {
		select {
		case ch <- msg:
			n++
		default:
		}
	}
	return n
}

func (s *Server) connectivity(w http.ResponseWriter, r *http.Request, _ *User, d *device) {
	if d == nil || d.ident != r.PathValue("id") {
		apiError(w, r, http.StatusForbidden, 1080, "Needs the server's own token")
		return
	}
	d.send(fmt.Sprintf(`<Message command="notifyConnectivity" asyncIdentifier="%s" connectivity="1" address="203.0.113.1" port="32400"/>`, esc(r.URL.Query().Get("asyncIdentifier"))))
}

// ---- hooks for tests

func (s *Server) find(name string) *User {
	for _, u := range s.users {
		if u.Name == name || name == "" && u.ID == 1001 {
			return u
		}
	}
	return nil
}

func (s *Server) labState(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	devs := []any{}
	for _, d := range s.sorted() {
		access := map[string]string{}
		for _, u := range s.users {
			if u.sees(d.owner) {
				access[u.Name] = d.accessOf(u)
			}
		}
		devs = append(devs, map[string]any{"machineIdentifier": d.ident, "access": access, "name": d.name, "owner": d.owner.Name, "token": d.token, "connections": d.connections, "presence": len(d.streams) > 0, "certificate": d.cert != nil, "hash": d.hash})
	}
	writeJSON(w, 200, map[string]any{"users": s.users, "devices": devs, "unknown": s.unknown})
}

func (s *Server) labAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		failure
		User, Code, Message, Machine, Name, Product, Version, URI string
		HTTPS                                                     bool
	}
	if b, _ := io.ReadAll(r.Body); len(b) > 0 {
		if err := json.Unmarshal(b, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	user := s.find(in.User)
	if user == nil {
		http.Error(w, "no such user", http.StatusNotFound)
		return
	}
	switch r.PathValue("action") {
	case "reset":
		s.reset()
	case "approve": // what a person does at plex.tv/link
		for _, p := range s.pins {
			if p.code == in.Code || in.Code == "" && p.token == "" {
				p.token = user.Token
				return
			}
		}
		http.Error(w, "no such PIN", http.StatusNotFound)
	case "fail":
		f := in.failure
		s.fail = append(s.fail, &f)
	case "event":
		if d := s.devices[in.Machine]; d == nil || d.send(in.Message) == 0 {
			http.Error(w, "the server has no event stream open", http.StatusConflict)
		}
	case "register": // lists a server that cannot register itself here
		s.devices[in.Machine] = &device{id: s.id(), ident: in.Machine, name: in.Name, product: "Plex Media Server", version: in.Version, platform: "Linux", provides: "server", owner: user, token: "server-" + random(8), hash: labHash(in.Machine), https: in.HTTPS, connections: []string{in.URI}, seen: time.Now(), streams: map[chan string]bool{make(chan string, 1): true}}
	default:
		http.NotFound(w, r)
	}
}
