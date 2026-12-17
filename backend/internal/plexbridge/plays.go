package plexbridge

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"

	"novastream/internal/jellyfinbridge"
	"novastream/internal/jellyfinbridge/dto"
)

// play is one playback of one client: what was decided, where the core's
// stream is and what the client last reported.
type play struct {
	secret  string // in the URLs of playlists and segments, which carry no token
	number  int64  // sessionKey
	session string
	caller  jellyfinbridge.Caller

	mu      sync.Mutex
	item    dto.BaseItemDto
	part    string // key of the version (mediaKey)
	source  dto.MediaSourceInfo
	verdict verdict
	wish    wish
	coreID  string // the core's play session
	stream  string // core path of the master playlist, with its query
	base    string // core path of the HLS session's files, once started
	file    string // its first playlist
	dash    *dashStream
	live    *live     // a conversion of live TV, which has
	begin   beginning // a place in the recording

	state   string
	offset  int64 // ms
	touched time.Time
	address string
	client  map[string]string // for /status/sessions
}

// playIdle is how long a playback without any request is kept.
const playIdle = 3 * time.Hour

// plays finds playbacks. Apps name one by the session of its stream and by
// their own playback session, which are often but not always the same.
type plays struct {
	mu   sync.Mutex
	last int64
	all  []*play
	ids  map[string]*play // profile|session
}

func newPlays() *plays { return &plays{ids: map[string]*play{}} }

func playID(c jellyfinbridge.Caller, session string) string { return c.Profile.ID + "|" + session }

// open returns the playback of a session, making it when new.
func (ps *plays) open(c jellyfinbridge.Caller, session string, also ...string) *play {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for i := len(ps.all) - 1; i >= 0; i-- {
		if p := ps.all[i]; p.idle() > playIdle {
			ps.dropLocked(p)
		}
	}
	if session == "" {
		session = randomHex(12)
	}
	p := ps.ids[playID(c, session)]
	if p == nil {
		ps.last++
		p = &play{secret: randomHex(16), number: ps.last, session: session, caller: c, touched: time.Now()}
		ps.all = append(ps.all, p)
	}
	for _, id := range append(also, session) {
		if id != "" {
			ps.ids[playID(c, id)] = p
		}
	}
	return p
}

func (p *play) idle() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return time.Since(p.touched)
}

func (p *play) touch() {
	p.mu.Lock()
	p.touched = time.Now()
	p.mu.Unlock()
}

func (ps *plays) find(c jellyfinbridge.Caller, session string) *play {
	if session == "" {
		return nil
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.ids[playID(c, session)]
}

// match returns the client's newest playback that ok accepts.
func (ps *plays) match(c jellyfinbridge.Caller, ok func(*play) bool) *play {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for i := len(ps.all) - 1; i >= 0; i-- {
		p := ps.all[i]
		// A player loading a file sends the token but may not name its device.
		if p.caller.Profile.ID != c.Profile.ID || c.DeviceID != "" && p.caller.DeviceID != c.DeviceID {
			continue
		}
		p.mu.Lock()
		hit := ok(p)
		p.mu.Unlock()
		if hit {
			return p
		}
	}
	return nil
}

func (ps *plays) bySecret(secret string) *play {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for _, p := range ps.all {
		if p.secret == secret {
			return p
		}
	}
	return nil
}

// active lists the playbacks clients report about.
func (ps *plays) active() []*play {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	var out []*play
	for _, p := range ps.all {
		p.mu.Lock()
		if p.state != "" && p.state != "stopped" && time.Since(p.touched) < 3*time.Minute {
			out = append(out, p)
		}
		p.mu.Unlock()
	}
	return out
}

func (ps *plays) remove(p *play) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.dropLocked(p)
}

func (ps *plays) dropLocked(p *play) {
	for id, other := range ps.ids {
		if other == p {
			delete(ps.ids, id)
		}
	}
	for i, other := range ps.all {
		if other == p {
			ps.all = append(ps.all[:i], ps.all[i+1:]...)
			return
		}
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
