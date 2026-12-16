package plexbridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"novastream/internal/jellyfinbridge/dto"
)

// Playback. An app first asks for a decision (is the file played as it is, or
// converted, and how), then loads the file or the conversion's playlist. Both
// come from the core; this file translates the questions and the URLs.

var errNoVersion = errors.New("no playable version")

// resolveWait is how long a decision waits for a title that has to be found
// first. Apps wait longer than the core's own answers do.
const resolveWait = 60 * time.Second

// as makes a request of a playback's client, for URLs that carry only the
// playback's secret.
func (p *play) as(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), callerKey{}, p.caller))
}

// versions lists an item's versions as the apps know them (mediaIndex), and
// the key of each.
func versions(it dto.BaseItemDto) ([]dto.MediaSourceInfo, func(i int) string) {
	sources := it.MediaSources
	if len(sources) == 0 {
		sources = []dto.MediaSourceInfo{{ID: it.ID}}
	}
	return sources, func(i int) string { return mediaKey(it.ID, sources, i) }
}

// prepare asks the core to play a version and fills in the playback.
func (s *Server) prepare(r *http.Request, p *play, it dto.BaseItemDto, index int, w wish) error {
	sources, keyOf := versions(it)
	if index >= len(sources) {
		index = 0
	}
	key := keyOf(index)
	pick := s.store.tracks(p.caller.Profile.ID, key)
	ask := map[string]any{
		"IsPlayback": true, "MediaSourceId": sources[index].ID, "EnableDirectPlay": false, "EnableDirectStream": true, "EnableTranscoding": true,
		"DeviceProfile": w.device(),
	}
	if pick.Audio != nil {
		ask["AudioStreamIndex"] = *pick.Audio
	}
	if pick.Subtitle != nil {
		ask["SubtitleStreamIndex"] = *pick.Subtitle
	}
	if n := w.limit(); n > 0 {
		ask["MaxStreamingBitrate"] = n
	}
	info, err := s.resolve(r, it.ID, ask)
	if err != nil {
		return err
	}
	src := info.MediaSources[0]
	if src.Name = sources[index].Name; src.RunTimeTicks == nil {
		src.RunTimeTicks = it.RunTimeTicks
	}
	pick.apply(&src)
	v := w.judge(factsOf(src))
	if i := w.picture(src); i > 0 && !v.direct {
		v.burn, v.video, v.videoCodec = true, false, "h264"
		ask["AllowVideoStreamCopy"] = false
		defer func() { p.burn(i) }()
	}
	if !v.direct && (!v.video || !v.audio) {
		// What may be copied depends on what this answer says about the
		// version: ask again with it.
		if !v.video {
			ask["AllowVideoStreamCopy"] = false
		}
		if !v.audio {
			ask["AllowAudioStreamCopy"] = false
		}
		if again, err := s.resolve(r, it.ID, ask); err == nil {
			info.PlaySessionID, src.TranscodingURL = again.PlaySessionID, again.MediaSources[0].TranscodingURL
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stream != src.TranscodingURL {
		p.base, p.file, p.dash = "", "", nil
	}
	p.item, p.part, p.source, p.verdict, p.wish = it, key, src, v, w
	p.coreID, p.stream, p.touched = info.PlaySessionID, src.TranscodingURL, time.Now()
	return nil
}

// picture returns the index of the chosen subtitle if a conversion has to draw
// it into the video: it is a picture itself and has no text to send.
func (w wish) picture(src dto.MediaSourceInfo) int {
	if src.DefaultSubtitleStreamIndex == nil || w.subtitles == "none" || w.subtitles == "sidecar" {
		return 0
	}
	for _, st := range src.MediaStreams {
		if st.Type == "Subtitle" && st.Index == *src.DefaultSubtitleStreamIndex && !st.IsTextSubtitleStream {
			return st.Index
		}
	}
	return 0
}

// burn asks the core's stream for the subtitle in the picture.
func (p *play) burn(index int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stream != "" && !strings.Contains(p.stream, "BurnSubtitle=") {
		p.stream += "&BurnSubtitle=" + strconv.Itoa(index)
	}
}

// resolve repeats PlaybackInfo until the version's streams are known: the core
// answers before a title that must be searched is found.
func (s *Server) resolve(r *http.Request, guid string, ask map[string]any) (dto.PlaybackInfoResponse, error) {
	deadline := time.Now().Add(resolveWait)
	for {
		var info dto.PlaybackInfoResponse
		if err := s.core(r, http.MethodPost, "/items/"+guid+"/playbackinfo", nil, ask, &info); err != nil {
			return info, err
		}
		if len(info.MediaSources) == 0 {
			return info, errNoVersion
		}
		if len(info.MediaSources[0].MediaStreams) > 0 || time.Now().After(deadline) {
			return info, nil
		}
		select {
		case <-r.Context().Done():
			return info, r.Context().Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// pathItem finds the item a path parameter names. Apps send the path alone or
// a whole URL.
func (s *Server) pathItem(r *http.Request, path string) (dto.BaseItemDto, error) {
	if i := strings.Index(path, "/library/metadata/"); i >= 0 {
		key := path[i+len("/library/metadata/"):]
		if j := strings.IndexAny(key, "/?"); j >= 0 {
			key = key[:j]
		}
		if guid, ok := s.guid(key); ok {
			return s.item(r, guid)
		}
	}
	return dto.BaseItemDto{}, coreError(http.StatusBadRequest)
}

// decide opens the playback a decision or start request is about.
func (s *Server) decide(r *http.Request) (*play, error) {
	w := wishOf(r)
	it, err := s.pathItem(r, param(r, "path"))
	if err != nil {
		return nil, err
	}
	p := s.plays.open(who(r), w.session, w.key)
	return p, s.prepare(r, p, it, w.mediaIndex, w)
}

func (s *Server) handleDecision(w http.ResponseWriter, r *http.Request) {
	p, err := s.decide(r)
	c := container().set("allowSync", false).set("identifier", libraryID)
	if errors.Is(err, errNoVersion) {
		msg := "Neither direct play nor conversion is available."
		reply(w, r, c.set("size", 0).set("generalDecisionCode", 2000).set("generalDecisionText", msg).
			set("directPlayDecisionCode", 3000).set("directPlayDecisionText", msg).set("transcodeDecisionCode", 4000).set("transcodeDecisionText", msg))
		return
	}
	if err != nil {
		s.refuse(w, err)
		return
	}
	p.mu.Lock()
	v, it, src, decided := p.verdict, p.item, p.source, p.wish.decided
	p.mu.Unlock()
	const converted = "Direct play not available; Conversion OK."
	switch {
	case v.direct && decided:
		c.set("mdeDecisionCode", v.code).set("mdeDecisionText", v.text)
	case v.direct:
		c.set("directPlayDecisionCode", v.code).set("directPlayDecisionText", v.text).set("generalDecisionCode", v.code).set("generalDecisionText", v.text)
	default:
		c.set("directPlayDecisionCode", v.code).set("directPlayDecisionText", v.text).set("generalDecisionCode", 1001).set("generalDecisionText", converted).
			set("transcodeDecisionCode", 1001).set("transcodeDecisionText", converted)
	}
	c.opt("resourceSession", p.caller.DeviceID)
	sec := s.sectionOf(r, s.sections(r), it)
	if sec.num != 0 {
		c.set("librarySectionID", sec.num).set("librarySectionTitle", sec.title).set("librarySectionUUID", sec.uuid())
	}
	n := s.metadata(it, view{section: sec, rich: true, sources: []dto.MediaSourceInfo{src}})
	s.mark(n, p)
	reply(w, r, c.add(n))
}

// refuse answers a request for something that cannot play. Apps repeat a
// temporary failure, so only those get one.
func (s *Server) refuse(w http.ResponseWriter, err error) {
	var ce coreError
	if errors.As(err, &ce) && ce >= 400 && ce < 500 {
		fail(w, http.StatusBadRequest)
		return
	}
	if errors.Is(err, errNoVersion) {
		fail(w, http.StatusNotFound)
		return
	}
	failWith(w, err)
}

// mark reduces an item to the version being played and says how it is
// delivered.
func (s *Server) mark(n *node, p *play) {
	p.mu.Lock()
	v, w, key, src := p.verdict, p.wish, p.part, p.source
	p.mu.Unlock()
	id := s.ids.num(key)
	for _, m := range n.all("Media") {
		m.set("id", id).set("selected", true)
		for _, part := range m.all("Part") {
			part.set("id", id).set("selected", true)
			s.markPart(m, part, key, src, v, w)
		}
	}
}

func (s *Server) markPart(m, part *node, key string, src dto.MediaSourceInfo, v verdict, w wish) {
	streams := part.all("Stream")
	i := 0
	for _, st := range src.MediaStreams { // ids belong to this version, not the first
		if st.Type != "Video" && st.Type != "Audio" && st.Type != "Subtitle" {
			continue
		}
		if i < len(streams) {
			id := s.ids.num(key + "#s" + strconv.Itoa(st.Index))
			streams[i].set("id", id)
			if streams[i].get("key") != nil {
				streams[i].set("key", "/library/streams/"+text(id))
			}
		}
		i++
	}
	if v.direct {
		part.set("decision", "directplay")
		if i := strings.LastIndexByte(part.str("key"), '/'); i > 0 {
			part.set("key", "/library/parts/"+part.str("id")+"/1"+part.str("key")[i:])
		}
		for _, st := range streams {
			st.set("location", "direct")
		}
		return
	}
	box, video, audio := "mpegts", "segments-av", "segments-av"
	if w.protocol == "dash" {
		box, video, audio = "mp4", "segments-video", "segments-audio"
	}
	name := resolution(v.width, v.height)
	if name != "" && name != "4k" && name != "sd" {
		name += "p"
	}
	bitrate := int64(0)
	if src.Bitrate != nil {
		bitrate = int64(*src.Bitrate) / 1000
	}
	if w.maxBitrate > 0 && bitrate > w.maxBitrate {
		bitrate = w.maxBitrate
	}
	for _, x := range []*node{m, part} {
		for _, drop := range []string{"key", "file", "size", "exists", "accessible", "aspectRatio"} {
			x.unset(drop)
		}
		x.set("container", box).set("protocol", w.protocol).opt("width", v.width).opt("height", v.height).opt("bitrate", bitrate)
		if box == "mp4" {
			x.set("optimizedForStreaming", true)
		}
	}
	m.set("videoCodec", v.videoCodec).opt("videoResolution", name).set("audioCodec", v.audioCodec)
	part.set("decision", "transcode")
	var keep []*node
	for _, st := range streams {
		switch st.num("streamType") {
		case 1:
			st.set("codec", v.videoCodec).opt("width", v.width).opt("height", v.height).set("decision", copied(v.video)).set("location", video)
		case 2:
			if st.get("selected") == nil {
				continue // a conversion has one audio track
			}
			st.set("codec", v.audioCodec).set("decision", copied(v.audio)).set("location", audio)
			if n := st.num("channels"); !v.audio && n > 2 {
				st.set("channels", 2)
				m.set("audioChannels", 2)
			}
		case 3:
			if st.get("selected") == nil || w.subtitles == "none" {
				continue
			}
			if v.burn {
				st.set("decision", "burn").set("location", video)
			} else {
				st.set("codec", "ass").set("container", "ass").set("format", "ass").set("decision", "transcode").set("location", "segments-subs")
			}
		}
		keep = append(keep, st)
	}
	part.kids = keep
}

func copied(yes bool) string {
	if yes {
		return "copy"
	}
	return "transcode"
}

// --- conversion --------------------------------------------------------------

// launch starts the core's stream of a playback and learns where its files
// are.
func (s *Server) launch(r *http.Request, p *play) error {
	p.mu.Lock()
	stream, base := p.stream, p.base
	p.mu.Unlock()
	if base != "" {
		return nil
	}
	if stream == "" {
		return errNoVersion
	}
	u, err := url.Parse(stream)
	if err != nil {
		return err
	}
	rec := httptest.NewRecorder()
	s.deps.Core.ServeAs(rec, s.coreRequest(r, http.MethodGet, u.Path, u.Query(), nil), p.caller)
	if rec.Code != http.StatusFound {
		return coreError(max(rec.Code, 500))
	}
	to, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		return err
	}
	i := strings.LastIndexByte(to.Path, '/')
	p.mu.Lock()
	p.base, p.file = to.Path[:i+1], to.Path[i+1:]
	p.mu.Unlock()
	return nil
}

// fetch loads a file of the playback's stream from the core.
func (s *Server) fetch(r *http.Request, p *play, name string) ([]byte, int) {
	p.mu.Lock()
	base := p.base
	p.mu.Unlock()
	req := s.coreRequest(r, http.MethodGet, base+name, nil, nil)
	req.Header.Del("Range")
	rec := httptest.NewRecorder()
	s.deps.Core.ServeAs(rec, req, p.caller)
	return rec.Body.Bytes(), rec.Code
}

func (s *Server) handleStart(w http.ResponseWriter, r *http.Request) {
	p, err := s.decide(r)
	if err == nil && p.verdict.direct {
		err = coreError(http.StatusBadRequest)
	}
	if err == nil {
		err = s.launch(r, p)
	}
	if err != nil {
		s.refuse(w, err)
		return
	}
	if ext := pathVar(r, "ext"); ext == "mpd" || ext == "" && p.wish.protocol == "dash" {
		s.sendManifest(w, r, p)
		return
	}
	prefix := "session/" + url.PathEscape(p.session) + "/" + p.secret + "/"
	body, code := s.fetch(r, p, p.file)
	if code != http.StatusOK {
		s.refuse(w, coreError(max(code, 500)))
		return
	}
	if bytes.Contains(body, []byte("#EXT-X-STREAM-INF")) {
		sendPlaylist(w, r, relink(body, prefix))
		return
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "#EXTM3U\n#EXT-X-STREAM-INF:PROGRAM-ID=1,BANDWIDTH=%d", p.bandwidth())
	if p.verdict.width > 0 && p.verdict.height > 0 {
		fmt.Fprintf(&out, ",RESOLUTION=%dx%d", p.verdict.width, p.verdict.height)
	}
	out.WriteString("\n" + prefix + p.file + "\n")
	sendPlaylist(w, r, out.Bytes())
}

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
