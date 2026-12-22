package plexbridge

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The link between the server and a Plex account. Once the owner has linked
// it, plex.tv lists the server to the owner and everyone they share it with,
// and hands each of them a token for it. The server learns these tokens (as
// hashes) by asking plex.tv, so after one sync it works without plex.tv;
// only tokens it has not seen yet need plex.tv.

var (
	errNotMember = errors.New("not a user of this server")
	errOffline   = errors.New("plex.tv cannot be reached")
	errNotLinked = errors.New("the server is not linked to a Plex account")
)

// linkState is what is kept on disk (0600: it holds the server token).
type linkState struct {
	SetupID      string       `json:"setupId"`
	ServerToken  string       `json:"serverToken,omitempty"`
	OwnerID      int64        `json:"ownerId,omitempty"`
	OwnerName    string       `json:"ownerName,omitempty"`
	Subscription bool         `json:"subscription,omitempty"`
	Members      []linkMember `json:"members,omitempty"`
	Synced       time.Time    `json:"synced,omitempty"`
	// plex.tv allows few certificate requests per server: when the last one
	// was sent, and whether its certificate is still to be fetched.
	CertAsked   time.Time `json:"certAsked,omitempty"`
	CertBlocked time.Time `json:"certBlocked,omitempty"`
	CertPending bool      `json:"certPending,omitempty"`
}

// linkMember is someone the server is shared with, or its owner.
type linkMember struct {
	ID         int64  `json:"id"`
	UUID       string `json:"uuid,omitempty"`
	Name       string `json:"name"`
	Owner      bool   `json:"owner,omitempty"`
	Home       bool   `json:"home,omitempty"`
	Restricted bool   `json:"restricted,omitempty"`
	TokenHash  string `json:"tokenHash,omitempty"` // SHA-256, never the token
}

type tokenVerdict struct {
	member linkMember
	ok     bool
	until  time.Time
	stale  time.Time // how long a yes may stand in while plex.tv is away
}

// link keeps the server linked: it publishes it, follows the users and their
// tokens, holds the event stream open and keeps the certificate fresh.
type link struct {
	s    *Server
	tv   *plexTV
	dir  string
	poke chan struct{}

	mu        sync.Mutex
	st        linkState
	byHash    map[string]linkMember
	verdicts  map[string]tokenVerdict
	lastSync  time.Time
	pin       *pendingPin
	published []string
	pubAt     time.Time
	pubFail   time.Time
	pubWait   time.Duration
	listed    bool
	ownerAt   time.Time
	certWant  string    // a reason to renew now (event from plex.tv)
	certTry   time.Time // last time plex.tv was asked about the certificate
	present   atomic.Bool
	lastErr   string
	cancel    context.CancelFunc // of the linked work
	work      sync.WaitGroup     // the linked work's goroutines
	stopped   bool
	life      context.Context // ends when the server stops
	end       context.CancelFunc
	asks      askLimit
	cat       catalogue // what Plex's guids name (discover.go)

	cert  atomic.Pointer[tls.Certificate]
	slots chan struct{} // token checks at plex.tv at once
}

type pendingPin struct {
	url     string
	expires time.Time
	cancel  context.CancelFunc
}

func newLink(s *Server, base, dir string) *link {
	life, end := context.WithCancel(context.Background())
	l := &link{s: s, life: life, end: end, dir: dir, poke: make(chan struct{}, 1), byHash: map[string]linkMember{}, verdicts: map[string]tokenVerdict{}, slots: make(chan struct{}, 16)}
	if dir != "" {
		if raw, err := os.ReadFile(filepath.Join(dir, "plextv.json")); err == nil {
			if err := json.Unmarshal(raw, &l.st); err != nil {
				log.Printf("[plex-bridge] plex.tv link not read: %v", err)
			}
		}
	}
	if l.st.SetupID == "" {
		b := make([]byte, 12)
		rand.Read(b)
		l.st.SetupID = hex.EncodeToString(b)
		l.saveLocked()
	}
	l.tv = &plexTV{base: base, client: &http.Client{Timeout: 20 * time.Second}, events: eventClient(base), machine: s.machineID, setupID: l.st.SetupID, name: s.name}
	l.index()
	l.loadCert()
	return l
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

func (l *link) index() {
	l.byHash = map[string]linkMember{}
	for _, m := range l.st.Members {
		if m.TokenHash != "" {
			l.byHash[m.TokenHash] = m
		}
	}
	if l.st.ServerToken != "" {
		l.byHash[hashToken(l.st.ServerToken)] = l.ownerLocked()
	}
}

func (l *link) ownerLocked() linkMember {
	for _, m := range l.st.Members {
		if m.ID == l.st.OwnerID {
			m.TokenHash = ""
			return m
		}
	}
	return linkMember{ID: l.st.OwnerID, Name: l.st.OwnerName, Owner: true, Home: true}
}

func (l *link) saveLocked() {
	if l.dir == "" {
		return
	}
	raw, err := json.Marshal(l.st)
	if err == nil {
		err = writeSecret(filepath.Join(l.dir, "plextv.json"), raw)
	}
	if err != nil {
		log.Printf("[plex-bridge] plex.tv link not saved: %v", err)
	}
}

func (l *link) linked() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.st.ServerToken != ""
}

// ownerID is the Plex account the server belongs to, or 0.
func (l *link) ownerID() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.st.OwnerID
}

// waiting reports whether a link waits for its owner's approval at plex.tv.
func (l *link) waiting() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pin != nil
}

// owner names the account the server belongs to, and whether it has Plex
// Pass, as plex.tv says.
func (l *link) owner() (string, bool, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.st.OwnerName, l.st.Subscription, l.st.ServerToken != ""
}

func (l *link) wake() {
	select {
	case l.poke <- struct{}{}:
	default:
	}
}

func (l *link) fail(format string, args ...any) {
	msg := strings.TrimSpace(fmt.Sprintf(format, args...))
	l.mu.Lock()
	l.lastErr = msg
	l.mu.Unlock()
	log.Printf("[plex-bridge] %s", msg)
}

// ---- who sends a token

// known finds the person behind a token without asking plex.tv: the owner
// by the server token, a user by a synced token or an earlier answer.
func (l *link) known(token string) (linkMember, error) {
	h := hashToken(token)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.st.ServerToken == "" {
		return linkMember{}, errNotLinked
	}
	if m, ok := l.byHash[h]; ok {
		return m, nil
	}
	if v, seen := l.verdicts[h]; seen && time.Now().Before(v.until) {
		if v.ok {
			return v.member, nil
		}
		return linkMember{}, errNotMember
	}
	return linkMember{}, errUnknown
}

var errUnknown = errors.New("token not known yet")

// member is known, else asks plex.tv (rarely: answers are kept). from is
// the client's address: anyone who reaches the port can make the bridge ask.
func (l *link) member(ctx context.Context, token, from string) (linkMember, error) {
	m, err := l.known(token)
	if !errors.Is(err, errUnknown) {
		return m, err
	}
	if looksLocal(token) {
		return linkMember{}, errNotMember // mediastorm's own, unknown to plex.tv
	}
	h := hashToken(token)
	l.mu.Lock()
	v, seen := l.verdicts[h]
	l.mu.Unlock()
	now := time.Now()
	if err := l.asks.allow(from, now); err != nil {
		if errors.Is(err, errOffline) && seen && v.ok && now.Before(v.stale) {
			return v.member, nil
		}
		return linkMember{}, err
	}
	select {
	case l.slots <- struct{}{}:
		defer func() { <-l.slots }()
	case <-ctx.Done():
		return linkMember{}, errOffline
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	u, err := l.tv.user(ctx, token, false)
	if err != nil {
		if code := status(err); code == http.StatusUnauthorized || code == http.StatusForbidden {
			l.mu.Lock()
			l.rememberLocked(h, tokenVerdict{until: now.Add(2 * time.Minute)})
			l.mu.Unlock()
			return linkMember{}, errNotMember
		}
		if seen && v.ok && now.Before(v.stale) {
			return v.member, nil
		}
		return linkMember{}, errOffline
	}
	m, ok := l.settle(h, u.ID, now)
	// A real account the list does not know yet: it may have been invited
	// just now.
	if !ok && l.syncSoon() {
		m, ok = l.settle(h, u.ID, now)
	}
	if !ok {
		return linkMember{}, errNotMember
	}
	return m, nil
}

// settle decides on a token of the Plex user id by the list as it is now,
// and keeps the answer. Deciding and keeping happen at once, so a sync that
// removes the user cannot fall between them.
func (l *link) settle(h string, id int64, now time.Time) (linkMember, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var m linkMember
	for _, x := range l.st.Members {
		if x.ID == id {
			m = x
			m.TokenHash = ""
		}
	}
	if m.ID == 0 && id == l.st.OwnerID && id != 0 {
		m = l.ownerLocked()
	}
	if m.ID == 0 {
		l.rememberLocked(h, tokenVerdict{until: now.Add(2 * time.Minute)})
		return linkMember{}, false
	}
	l.rememberLocked(h, tokenVerdict{member: m, ok: true, until: now.Add(15 * time.Minute), stale: now.Add(24 * time.Hour)})
	return m, true
}

const maxVerdicts = 4096

// rememberLocked keeps a verdict. When there are too many, refusals and
// spent answers go first: what still lets someone in stays.
func (l *link) rememberLocked(h string, v tokenVerdict) {
	if len(l.verdicts) >= maxVerdicts {
		now := time.Now()
		for k, old := range l.verdicts {
			if !old.ok || now.After(old.until) && now.After(old.stale) {
				delete(l.verdicts, k)
			}
		}
		for k := range l.verdicts {
			if len(l.verdicts) < maxVerdicts {
				break
			}
			delete(l.verdicts, k)
		}
	}
	l.verdicts[h] = v
}

// looksLocal is a token as mediastorm makes them (32 random bytes): plex.tv
// has never seen it, so it is not sent there.
func looksLocal(token string) bool {
	b, err := base64.URLEncoding.DecodeString(token)
	return err == nil && len(b) == 32
}

// askLimit bounds how often unknown tokens are taken to plex.tv: per client
// and for all together, per minute.
type askLimit struct {
	mu   sync.Mutex
	at   time.Time
	all  int
	from map[string]int
}

const (
	asksPerClient = 10
	asksPerMinute = 60
)

func (a *askLimit) allow(from string, now time.Time) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if now.Sub(a.at) >= time.Minute || a.from == nil {
		a.at, a.all, a.from = now, 0, map[string]int{}
	}
	if a.from[from] >= asksPerClient {
		return errNotMember // one client with ever new tokens is guessing
	}
	if a.all >= asksPerMinute {
		return errOffline
	}
	a.from[from]++
	a.all++
	return nil
}

// syncSoon syncs the users unless that happened in the last 30 seconds. It
// does not hang on the request that wanted it.
func (l *link) syncSoon() bool {
	l.mu.Lock()
	if time.Since(l.lastSync) < 30*time.Second {
		l.mu.Unlock()
		return false
	}
	l.lastSync = time.Now()
	l.mu.Unlock()
	ctx, cancel := context.WithTimeout(l.life, 20*time.Second)
	defer cancel()
	return l.sync(ctx) == nil
}

// sync fetches who may use the server and with which token.
func (l *link) sync(ctx context.Context) error {
	l.mu.Lock()
	token := l.st.ServerToken
	l.lastSync = time.Now()
	l.mu.Unlock()
	if token == "" {
		return errNotLinked
	}
	list, err := l.tv.accessTokens(ctx, token)
	if err != nil {
		l.fail("users not synced from plex.tv: %v", err)
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped || l.st.ServerToken != token {
		return errNotLinked // what is on disk is another server's by now
	}
	var members []linkMember
	for _, a := range list {
		m := linkMember{ID: a.Invited.ID, UUID: a.Invited.UUID, Name: a.Invited.Username, Owner: a.Invited.ID == l.st.OwnerID,
			Home: a.Invited.Home == "1", Restricted: a.Invited.Restricted == "1"}
		if m.Name == "" {
			m.Name = a.Invited.Title
		}
		if a.Token != "" {
			m.TokenHash = hashToken(a.Token)
		}
		if m.ID != 0 {
			members = append(members, m)
		}
	}
	if !slices.ContainsFunc(members, func(m linkMember) bool { return m.Owner }) {
		members = append([]linkMember{{ID: l.st.OwnerID, Name: l.st.OwnerName, Owner: true, Home: true}}, members...)
	}
	l.st.Members, l.st.Synced = members, time.Now()
	// Who was refused may be invited now; who was removed loses access. The
	// others keep their answer, and with it the fallback while plex.tv is
	// away.
	byID := map[int64]linkMember{}
	for _, m := range members {
		m.TokenHash = ""
		byID[m.ID] = m
	}
	for h, v := range l.verdicts {
		if m, ok := byID[v.member.ID]; v.ok && ok {
			v.member = m
			l.verdicts[h] = v
		} else {
			delete(l.verdicts, h)
		}
	}
	l.index()
	l.saveLocked()
	return nil
}
