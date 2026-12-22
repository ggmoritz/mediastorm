package plexbridge

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// bandwidth is what a conversion needs, in bit/s.
func (p *play) bandwidth() int64 {
	rate := int64(4_000_000)
	if p.source.Bitrate != nil && *p.source.Bitrate > 0 {
		rate = int64(*p.source.Bitrate)
	}
	if m := p.wish.maxBitrate * 1000; m > 0 && m < rate {
		rate = m
	}
	return rate
}

func sendPlaylist(w http.ResponseWriter, r *http.Request, body []byte) {
	send(w, r, "application/vnd.apple.mpegurl", body)
}

func send(w http.ResponseWriter, r *http.Request, kind string, body []byte) {
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

var uriAttr = regexp.MustCompile(`URI="([^"]*)"`)

// relink rewrites a playlist's URLs: they lose the core's token and get a
// prefix.
func relink(body []byte, prefix string) []byte {
	clean := func(u string) string {
		u, _, _ = strings.Cut(u, "?")
		return prefix + u[strings.LastIndexByte(u, '/')+1:]
	}
	lines := strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n")
	for i, line := range lines {
		switch {
		case strings.HasPrefix(line, "#"):
			lines[i] = uriAttr.ReplaceAllStringFunc(line, func(m string) string { return `URI="` + clean(m[5:len(m)-1]) + `"` })
		case strings.TrimSpace(line) != "":
			lines[i] = clean(strings.TrimSpace(line))
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

// streaming finds the conversion a URL's secret belongs to. Players load the
// files without any header, so the secret is what authorises them.
func (s *Server) streaming(w http.ResponseWriter, r *http.Request) (p *play, base string) {
	p = s.plays.bySecret(pathVar(r, "secret"))
	if p != nil {
		if _, ok := s.profile(p.caller.Profile.ID); !ok {
			fail(w, http.StatusNotFound) // deleted or expired while it plays
			return nil, ""
		}
		p.touch()
		p.mu.Lock()
		base = p.base
		p.mu.Unlock()
	}
	if base == "" {
		fail(w, http.StatusNotFound)
		return nil, ""
	}
	return p, base
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	p, base := s.streaming(w, r)
	if p == nil {
		return
	}
	file := pathVar(r, "file")
	if strings.ContainsAny(file, `/\`) {
		fail(w, http.StatusNotFound)
		return
	}
	if p.live != nil && file == "live.mpd" {
		s.sendLiveManifest(w, p.as(r), p)
		return
	}
	if p.live != nil && strings.HasSuffix(file, ".m3u8") {
		s.sendLive(w, p.as(r), p)
		return
	}
	if strings.HasSuffix(file, ".m3u8") {
		body, code := s.fetch(r, p, file)
		if code != http.StatusOK {
			fail(w, code)
			return
		}
		sendPlaylist(w, r, relink(body, ""))
		return
	}
	s.pass(w, p.as(r), base+file, nil)
}

// handleStop ends a conversion. Apps also stop one they only asked about.
func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	if p := s.plays.find(who(r), param(r, "session")); p != nil {
		p.mu.Lock()
		core := p.coreID
		p.base, p.file, p.dash = "", "", nil
		if p.live != nil { // the recording goes on until it is released
			core = ""
		}
		p.mu.Unlock()
		if core != "" {
			_ = s.core(r, http.MethodDelete, "/videos/activeencodings", url.Values{"PlaySessionId": {core}, "DeviceId": {p.caller.DeviceID}}, nil, nil)
		}
	}
	done(w)
}

func (s *Server) handlePing(w http.ResponseWriter, r *http.Request) {
	p := s.plays.find(who(r), param(r, "session"))
	if p == nil {
		fail(w, http.StatusNotFound)
		return
	}
	p.touch()
	p.mu.Lock()
	core := p.coreID
	p.mu.Unlock()
	_ = s.core(r, http.MethodPost, "/sessions/playing/ping", url.Values{"PlaySessionId": {core}}, nil, nil)
	done(w)
}

// --- files -------------------------------------------------------------------

// partPlay returns the playback that loads a version's file, opening one for
// a client that never asked for a decision.
func (s *Server) partPlay(r *http.Request, key string) (*play, error) {
	c := who(r)
	if p := s.plays.match(c, func(p *play) bool { return p.part == key && p.coreID != "" && p.state != "stopped" }); p != nil {
		p.touch()
		return p, nil
	}
	guid, _, ok := splitPart(key)
	if !ok {
		return nil, coreError(http.StatusNotFound)
	}
	it, err := s.item(r, guid)
	if err != nil {
		return nil, err
	}
	sources, keyOf := versions(it)
	for i := range sources {
		if keyOf(i) == key {
			w := wishOf(r)
			w.direct, w.decided = true, true
			p := s.plays.open(c, w.session, w.key)
			return p, s.prepare(r, p, it, i, w)
		}
	}
	return nil, coreError(http.StatusNotFound)
}

func (s *Server) handlePart(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.ParseInt(pathVar(r, "id"), 10, 64)
	key, ok := s.ids.key(n)
	if !ok {
		fail(w, http.StatusNotFound)
		return
	}
	p, err := s.partPlay(r, key)
	if err != nil {
		if errors.Is(err, errNoVersion) {
			err = coreError(http.StatusNotFound)
		}
		failWith(w, err)
		return
	}
	p.mu.Lock()
	guid, core := p.item.ID, p.coreID
	p.mu.Unlock()
	s.pass(w, r, "/videos/"+guid+"/stream", url.Values{"PlaySessionId": {core}, "static": {"true"}})
}

// handleChoose stores the tracks picked for a version.
func (s *Server) handleChoose(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.ParseInt(pathVar(r, "id"), 10, 64)
	key, ok := s.ids.key(n)
	if _, _, part := splitPart(key); !ok || !part {
		fail(w, http.StatusNotFound)
		return
	}
	index := func(name string) *int {
		id, err := strconv.ParseInt(param(r, name), 10, 64)
		if err != nil {
			return nil
		}
		none := -1
		if id == 0 {
			return &none
		}
		stream, _ := s.ids.key(id)
		if of, i, ok := splitStream(stream); ok && of == key {
			return &i
		}
		return nil
	}
	audio, subtitle := index("audioStreamID"), index("subtitleStreamID")
	s.store.change(func(d *storeData) {
		id := who(r).Profile.ID + "|" + key
		c := d.Tracks[id]
		if audio != nil && *audio >= 0 {
			c.Audio = audio
		}
		if subtitle != nil {
			c.Subtitle = subtitle
		}
		d.Tracks[id] = c
	})
	done(w)
}

// handleStream sends an external subtitle.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.ParseInt(pathVar(r, "id"), 10, 64)
	stream, _ := s.ids.key(n)
	key, index, ok := splitStream(stream)
	if !ok {
		fail(w, http.StatusNotFound)
		return
	}
	p, err := s.partPlay(r, key)
	if err != nil {
		failWith(w, err)
		return
	}
	format := pathVar(r, "ext")
	if format == "" {
		format = "srt"
	}
	s.sendSubtitle(w, r, p, index, format)
}
