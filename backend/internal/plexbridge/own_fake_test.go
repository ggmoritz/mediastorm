package plexbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"novastream/config"
	"novastream/internal/jellyfinbridge/dto"
	"novastream/models"
)

// plexWorld is a plex.tv with several accounts and servers. An account's token
// is "acct-" and its number, a server's token "srv-" and a running number. A
// guest of a server (Plex Home or shared) has "guest-<number>-<server token>".
type plexWorld struct {
	mu      sync.Mutex
	down    bool
	pins    map[string]int // code -> account that approved it, 0: nobody yet
	claims  map[string]int // claim token -> account
	devices map[string]*plexDevice
	made    int
	srv     *httptest.Server
	hold    *held
}

// held is one answer of plex.tv that is on its way for as long as a test
// wants. What was asked for is done by then.
type held struct {
	match            func(*http.Request) bool
	reached, release chan struct{}
}

func (f *plexWorld) holdNext(match func(*http.Request) bool) *held {
	g := &held{match: match, reached: make(chan struct{}), release: make(chan struct{})}
	f.do(func() { f.hold = g })
	return g
}

type plexDevice struct {
	owner     int
	token     string
	name      string
	published []string
	guests    []int
}

func newPlexWorld(t *testing.T) *plexWorld {
	f := &plexWorld{pins: map[string]int{}, claims: map[string]int{}, devices: map[string]*plexDevice{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(func() { f.srv.CloseClientConnections(); f.srv.Close() })
	return f
}

func (f *plexWorld) byToken(tok string) (string, *plexDevice) {
	for id, d := range f.devices {
		if d.token == tok {
			return id, d
		}
	}
	return "", nil
}

func (f *plexWorld) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	if g := f.hold; g != nil && g.match(r) {
		f.hold = nil
		defer func() { close(g.reached); <-g.release }() // after the unlock
	}
	defer f.mu.Unlock()
	if f.down {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	q := r.URL.Query()
	tok := r.Header.Get("X-Plex-Token")
	for _, k := range []string{"auth_token", "X-Plex-Token"} {
		if tok == "" {
			tok = q.Get(k)
		}
	}
	account := 0
	if n, ok := strings.CutPrefix(tok, "acct-"); ok {
		account, _ = strconv.Atoi(n)
	}
	id, dev := f.byToken(tok)
	user := account
	if dev != nil {
		user = dev.owner
	}
	switch path := r.URL.Path; {
	case r.Method == http.MethodPost && path == "/api/v2/pins":
		f.made++
		code := fmt.Sprintf("pin%d", f.made)
		f.pins[code] = 0
		fmt.Fprintf(w, `{"id":%d,"code":%q,"expiresIn":1800}`, f.made, code)
	case strings.HasPrefix(path, "/api/v2/pins/"):
		if who := f.pins[q.Get("code")]; who != 0 {
			fmt.Fprintf(w, `{"id":1,"code":"x","authToken":"acct-%d"}`, who)
		} else {
			fmt.Fprint(w, `{"id":1,"code":"x","authToken":null}`)
		}
	case path == "/api/v2/user" && user != 0:
		fmt.Fprintf(w, `{"id":%d,"uuid":"u%d","username":"person%d"}`, user, user, user)
	case path == "/api/claim/token.json" && account != 0:
		f.made++
		claim := fmt.Sprintf("claim-%d", f.made)
		f.claims[claim] = account
		fmt.Fprintf(w, `{"token":%q}`, claim)
	case path == "/api/claim/exchange":
		who, machine := f.claims[q.Get("token")], r.Header.Get("X-Plex-Client-Identifier")
		if d := f.devices[machine]; who == 0 || d != nil && d.owner != who {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		f.made++
		d := &plexDevice{owner: who, token: fmt.Sprintf("srv-%d", f.made), name: r.Header.Get("X-Plex-Device-Name")}
		f.devices[machine] = d
		fmt.Fprintf(w, `<user><authentication-token>%s</authentication-token></user>`, d.token)
	case dev == nil:
		w.WriteHeader(http.StatusUnauthorized)
	case r.Method == http.MethodPut && path == "/devices/"+id:
		dev.published, dev.name = q["Connection[][uri]"], r.Header.Get("X-Plex-Device-Name")
	case path == "/servers.xml":
		_, _ = io.Copy(io.Discard, r.Body)
	case path == "/api/v2/resources":
		var out []map[string]any
		for m, d := range f.devices {
			if d.owner == dev.owner {
				out = append(out, map[string]any{"clientIdentifier": m, "provides": "server"})
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	case path == "/api/v2/server/access_tokens":
		fmt.Fprintf(w, `<access_tokens><access_token token=%q owned="1"><invited id="%d" username="person%d" home="1"/></access_token>`, dev.token, dev.owner, dev.owner)
		for _, g := range dev.guests {
			fmt.Fprintf(w, `<access_token token="guest-%d-%s" owned="0"><invited id="%d" username="person%d" home="1"/></access_token>`, g, dev.token, g, g)
		}
		fmt.Fprint(w, `</access_tokens>`)
	case path == "/services/pubsub/servers":
		fmt.Fprintf(w, `<Servers><Server host=%q/></Servers>`, r.Host)
	case strings.HasPrefix(path, "/sub/eventsource/"):
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		f.mu.Unlock()
		<-r.Context().Done()
		f.mu.Lock()
	case path == "/devices.xml":
		fmt.Fprint(w, `<MediaContainer>`)
		for m, d := range f.devices {
			if d.owner == dev.owner {
				fmt.Fprintf(w, `<Device id=%q clientIdentifier=%q provides="server"/>`, m, m)
			}
		}
		fmt.Fprint(w, `</MediaContainer>`)
	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/devices/"):
		delete(f.devices, strings.TrimSuffix(strings.TrimPrefix(path, "/devices/"), ".xml"))
	default:
		w.WriteHeader(http.StatusServiceUnavailable) // no certificates here
	}
}

func (f *plexWorld) do(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

// device is what plex.tv knows of a server; nil: nothing.
func (f *plexWorld) device(machine string) *plexDevice {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d := f.devices[machine]; d != nil {
		c := *d
		return &c
	}
	return nil
}

// tenants are mediastorm's accounts and profiles, which tests change.
type tenants struct {
	mu       sync.Mutex
	profiles []models.User
	accounts map[string]bool // true: expired
}

func newTenants() *tenants {
	return &tenants{profiles: testUsers{}.ListAll(), accounts: map[string]bool{"a1": false, "a2": false}}
}

func (p *tenants) ListAll() []models.User {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.profiles)
}

func (p *tenants) Get(id string) (models.User, bool) {
	for _, u := range p.ListAll() {
		if u.ID == id {
			return u, true
		}
	}
	return models.User{}, false
}

func (p *tenants) BelongsToAccount(profile, account string) bool {
	u, ok := p.Get(profile)
	return ok && u.AccountID == account
}

func (p *tenants) IsExpired(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.accounts[id]
}

// tenantAccounts are the accounts of tenants.
type tenantAccounts struct{ *tenants }

func (p tenantAccounts) Get(id string) (models.Account, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.accounts[id]
	return models.Account{ID: id, Username: "name of " + id}, ok
}

func (p *tenants) do(fn func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fn()
}

func (p *tenants) remove(profile string) {
	p.do(func() {
		p.profiles = slices.DeleteFunc(p.profiles, func(u models.User) bool { return u.ID == profile })
	})
}

// house is a bridge with its controller, on real ports.
type house struct {
	*Controller
	t      *testing.T
	tv     *plexWorld
	people *tenants
	core   *testCore
	dir    string
	ports  []int

	mu  sync.Mutex
	cfg config.PlexBridgeSettings
}

func freePorts(t *testing.T, n int) []int {
	var out []int
	for range n {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		out = append(out, l.Addr().(*net.TCPAddr).Port)
	}
	return out
}

func portList(ports []int) string {
	var out []string
	for _, p := range ports {
		out = append(out, strconv.Itoa(p))
	}
	return strings.Join(out, ",")
}

// newHouse is a bridge with own accounts on: ports[0] is the main server's,
// the others are for own accounts.
func newHouse(t *testing.T) *house {
	h := &house{t: t, tv: newPlexWorld(t), people: newTenants(), dir: t.TempDir(), ports: freePorts(t, 4)}
	h.core = &testCore{routes: map[string]http.HandlerFunc{}}
	h.core.answer("GET /userviews", dto.QueryResult[dto.BaseItemDto]{Items: []dto.BaseItemDto{{ID: "lib1", Name: "Movies", CollectionType: dto.CollectionMovies}}})
	h.core.answer("GET /items/"+filmGUID, dto.BaseItemDto{ID: filmGUID, Name: "Film", Type: dto.KindMovie})
	h.cfg = config.PlexBridgeSettings{Enabled: true, Host: "127.0.0.1", Port: h.ports[0], ServerName: "house", OwnAccounts: true, OwnAccountPorts: portList(h.ports[1:])}
	h.boot()
	return h
}

// boot starts mediastorm's part of it, as at every start.
func (h *house) boot() {
	h.Controller = NewController()
	h.Configure(Deps{CacheDir: h.dir, Core: h.core, Sessions: testSessions{}, Users: h.people, Accounts: tenantAccounts{h.people}, PlexTV: h.tv.srv.URL,
		Settings: func() (config.PlexBridgeSettings, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.cfg, nil
		}})
	c := h.Controller
	h.t.Cleanup(func() { c.Shutdown(context.Background()) })
	h.apply(func(*config.PlexBridgeSettings) {})
}

func (h *house) restart() {
	h.t.Helper()
	h.Shutdown(context.Background())
	h.boot()
}

func (h *house) apply(change func(*config.PlexBridgeSettings)) error {
	h.mu.Lock()
	change(&h.cfg)
	cfg := h.cfg
	h.mu.Unlock()
	return h.Apply(cfg)
}

// link links a profile with a Plex account, as its user does.
func (h *house) link(profile string, plexAccount int) *own {
	h.t.Helper()
	p, _ := h.people.Get(profile)
	page, err := h.LinkOwn(context.Background(), profile, p.AccountID)
	if err != nil {
		h.t.Fatalf("link %s: %v", profile, err)
	}
	h.approve(page, plexAccount)
	waitFor(h.t, profile+" linked and listed", func() bool { s := h.Own(profile, p.AccountID); return s.Linked && s.Listed })
	return h.entry(profile)
}

func (h *house) approve(page string, plexAccount int) {
	h.t.Helper()
	_, rest, _ := strings.Cut(page, "code=")
	code, _, _ := strings.Cut(rest, "&")
	h.tv.do(func() {
		if _, ok := h.tv.pins[code]; !ok {
			h.t.Errorf("no PIN in %s", page)
		}
		h.tv.pins[code] = plexAccount
	})
}

func (h *house) entry(profile string) *own {
	h.own.mu.Lock()
	defer h.own.mu.Unlock()
	if e := h.own.all[profile]; e != nil {
		c := own{Profile: e.Profile, Account: e.Account, Machine: e.Machine, Port: e.Port, Parting: e.Parting, up: e.up, err: e.err}
		return &c
	}
	return nil
}

// ask asks the server on a port as an app does; -1: nobody listens.
func (h *house) ask(port int, token, path string) (int, string) {
	return h.send(http.MethodGet, port, token, path)
}

func (h *house) send(method string, port int, token, path string) (int, string) {
	h.t.Helper()
	r, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
	if err != nil {
		h.t.Fatal(err)
	}
	if token != "" {
		r.Header.Set("X-Plex-Token", token)
	}
	r.Header.Set("X-Plex-Client-Identifier", "app")
	r.Header.Set("Accept", "application/json")
	r.Close = true
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return -1, ""
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(body)
}

func (h *house) serverToken(machine string) string {
	h.t.Helper()
	d := h.tv.device(machine)
	if d == nil {
		h.t.Fatalf("plex.tv does not know the server %s", machine)
	}
	return d.token
}

// oldLink puts a link into the folder as the bridge kept it before own
// accounts existed.
func (h *house) oldLink(machine string, account int) {
	h.t.Helper()
	dir := filepath.Join(h.dir, "plex_bridge")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		h.t.Fatal(err)
	}
	token := "srv-old"
	h.tv.do(func() { h.tv.devices[machine] = &plexDevice{owner: account, token: token} })
	state := fmt.Sprintf(`{"setupId":"setup-old","serverToken":%q,"ownerId":%d,"ownerName":"person%d"}`, token, account, account)
	for name, body := range map[string]string{"plextv.json": state, "machine_id": machine + "\n",
		"choices.json": `{"ratings":{"p1|` + filmGUID + `":7}}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			h.t.Fatal(err)
		}
	}
}
