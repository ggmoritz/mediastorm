package plexbridge

import (
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"novastream/internal/jellyfinbridge"
	"novastream/internal/jellyfinbridge/dto"
)

// Watching live TV. An app tunes a channel and gets a live session: the server
// records the channel from then on. What it plays is a conversion of that
// session, which begins at the present or, with an offset, in what has been
// recorded. Here the core's live stream is the recording, and a conversion is
// a playlist that begins somewhere in it.

// live is one tuned channel of one client.
type live struct {
	id       string
	session  string // X-Plex-Session-Identifier of the tune request
	activity string // the recording as an activity (X-Plex-Activity)
	caller   jellyfinbridge.Caller
	channel  dto.BaseItemDto
	airing   *dto.BaseItemDto // the programme on at the tune, if the guide knows it
	created  time.Time
	stream   *play // the core's stream

	mu      sync.Mutex
	began   time.Time // when the recording's first picture was sent
	list    []piece   // the recorded segments still there, oldest first
	shift   int       // added to the core's numbers, which start anew with its stream
	cut     bool      // the core's stream was started anew
	inits   liveInits // for DASH (live_dash.go)
	touched time.Time
}

// piece is a recorded segment. Times are seconds since the recording began.
type piece struct {
	number       int
	start, dur   float64
	file         string
	discontinued bool
}

func (p piece) end() float64 { return p.start + p.dur }

// liveIdle is how long a live session is kept after the last request. The core
// ends its stream sooner, and gets it back when the app does.
const liveIdle = 15 * time.Minute

type lives struct {
	mu    sync.Mutex
	all   map[string]*live
	ended func(*live) // told of every session that ends
}

func newLives() *lives { return &lives{all: map[string]*live{}} }

func (ls *lives) add(l *live) {
	ls.mu.Lock()
	var gone []*live
	for id, old := range ls.all {
		old.mu.Lock()
		idle := time.Since(old.touched)
		old.mu.Unlock()
		if idle > liveIdle {
			delete(ls.all, id)
			gone = append(gone, old)
		}
	}
	ls.all[l.id] = l
	ls.mu.Unlock()
	for _, old := range gone {
		ls.end(old)
	}
}

func (ls *lives) remove(l *live) {
	ls.mu.Lock()
	_, had := ls.all[l.id]
	delete(ls.all, l.id)
	ls.mu.Unlock()
	if had {
		ls.end(l)
	}
}

func (ls *lives) end(l *live) {
	if ls.ended != nil {
		ls.ended(l)
	}
}

// find returns a live session of the profile that ok accepts.
func (ls *lives) find(c jellyfinbridge.Caller, ok func(*live) bool) *live {
	for _, l := range ls.of(c) {
		if ok(l) {
			return l
		}
	}
	return nil
}

// of lists the profile's live sessions.
func (ls *lives) of(c jellyfinbridge.Caller) []*live {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	var out []*live
	for _, l := range ls.all {
		if l.caller.Profile.ID == c.Profile.ID {
			out = append(out, l)
		}
	}
	return out
}

const livePath = "/livetv/sessions/"

func (l *live) key() string { return livePath + l.id }

// operation names the recording behind the session.
func (l *live) operation(s *Server) string { return s.channelKey(l.channel) + "-" + l.session }

// liveAt finds the live session a path names.
func (s *Server) liveAt(r *http.Request, path string) *live {
	_, id, ok := strings.Cut(path, livePath)
	if !ok {
		return nil
	}
	if i := strings.IndexAny(id, "/?"); i >= 0 {
		id = id[:i]
	}
	l := s.lives.find(who(r), func(l *live) bool { return l.id == id })
	if l != nil {
		l.touch()
	}
	return l
}

func (l *live) touch() {
	l.mu.Lock()
	l.touched = time.Now()
	l.mu.Unlock()
}

// handleTune starts a live session. A channel that cannot be received is told
// in the answer, not by its status.
func (s *Server) handleTune(w http.ResponseWriter, r *http.Request) {
	refused := func() {
		reply(w, r, container().set("size", 0).set("message", "Could not tune channel. Please check your tuner or antenna.").set("status", -1))
	}
	guid, ok := s.guid(pathVar(r, "channel"))
	if !ok {
		refused()
		return
	}
	channel, err := s.item(r, guid)
	if err != nil || channel.Type != dto.KindTvChannel {
		refused()
		return
	}
	session := param(r, "X-Plex-Session-Identifier")
	if session == "" {
		session = randomHex(12)
	}
	// Switching channels within a session gives the old one's tuner back first.
	if old := s.lives.find(who(r), func(l *live) bool { return l.session == session }); old != nil {
		s.release(r, old)
	}
	now := time.Now()
	l := &live{id: uuid(), session: session, activity: uuid(), caller: who(r), channel: channel, airing: s.airingNow(r, channel.ID, now), created: now, touched: now}
	l.stream = &play{session: session, caller: l.caller, item: channel}
	if err := s.receive(r, l); err != nil {
		refused()
		return
	}
	s.awaitRecording(r, l)
	s.lives.add(l)
	s.grabActivity(l, "started")
	// Plex Web gives up on a tune without the activity ("No activity").
	w.Header().Set("X-Plex-Activity", l.activity)
	w.Header().Add("Access-Control-Expose-Headers", "X-Plex-Activity")
	reply(w, r, container().add(s.subscriptionNode(r, l)))
}

// subscriptionNode is what a live session is recorded by. Plex Web reads it
// again by its key. Its timeline is what is on: Plex Web needs the programme
// on air in it once the recording is known.
func (s *Server) subscriptionNode(r *http.Request, l *live) *node {
	on := s.liveNode(l)
	if l.airing != nil {
		on = s.programmeNode(r, *l.airing)
	}
	return el("MediaSubscription").set("key", text(s.ids.brief("live:"+l.id))).set("type", 4).set("createdAt", l.created.Unix()).
		set("title", "This Episode").set("airingsType", "New Airings Only").set("channelIdentifier", s.channelKey(l.channel)).
		add(s.operationNode(l), el("Timeline").add(on).one(), el("AlsoAiring").one())
}

func (s *Server) handleSubscription(w http.ResponseWriter, r *http.Request) {
	id := pathVar(r, "id")
	l := s.lives.find(who(r), func(l *live) bool { return text(s.ids.brief("live:"+l.id)) == id })
	if l == nil {
		fail(w, http.StatusNotFound)
		return
	}
	l.touch()
	reply(w, r, container().add(s.subscriptionNode(r, l)))
}

// handleActivities lists what the server is doing for the profile: the
// recordings behind its live sessions.
func (s *Server) handleActivities(w http.ResponseWriter, r *http.Request) {
	c := container()
	for _, l := range s.lives.of(who(r)) {
		a := s.activity(l, false)
		ctx, values := el("Context"), a["Context"].(map[string]any)
		for _, k := range slices.Sorted(maps.Keys(values)) {
			ctx.set(k, values[k])
		}
		n := el("Activity")
		for _, k := range []string{"uuid", "type", "cancellable", "userID", "title", "subtitle", "progress"} {
			n.set(k, a[k])
		}
		c.add(n.add(ctx.one()))
	}
	reply(w, r, c.set("size", len(c.kids)))
}

// grabActivity announces a live session as the real server does its
// recording of the channel: an activity "grabber.grab" that starts with the
// tune and ends with the session. The tune's answer names it.
func (s *Server) grabActivity(l *live, event string) {
	s.events.tell(s, l.caller.Profile.ID, "activity", "ActivityNotification", map[string]any{"event": event, "uuid": l.activity, "Activity": s.activity(l, event == "ended")})
}

func (s *Server) activity(l *live, ended bool) map[string]any {
	progress, ctx := 0, map[string]any{"deviceID": dvrKey, "grabber": "tv.plex.grabbers.hdhomerun", "source": "provider://tv.plex.providers.epg.xmltv",
		"subscriptionID": text(s.ids.brief("live:" + l.id))}
	if ended {
		progress = 100
	} else {
		ctx["status"] = "inprogress"
	}
	return map[string]any{"uuid": l.activity, "type": "grabber.grab", "cancellable": true, "userID": 1, "title": "Recording", "subtitle": "Live TV - Session",
		"progress": progress, "Context": ctx}
}

func uuid() string {
	h := randomHex(16)
	return h[:8] + "-" + h[8:12] + "-4" + h[13:16] + "-a" + h[17:20] + "-" + h[20:]
}

// receive opens the core's stream of the session's channel.
func (s *Server) receive(r *http.Request, l *live) error {
	var info dto.PlaybackInfoResponse
	ask := map[string]any{"IsPlayback": true, "EnableDirectPlay": false, "EnableDirectStream": true, "EnableTranscoding": true}
	if err := s.core(r, http.MethodPost, "/items/"+l.channel.ID+"/playbackinfo", nil, ask, &info); err != nil {
		return err
	}
	if len(info.MediaSources) == 0 {
		return errNoVersion
	}
	p := l.stream
	p.mu.Lock()
	p.source, p.coreID, p.stream, p.base, p.file = info.MediaSources[0], info.PlaySessionID, info.MediaSources[0].TranscodingURL, "", ""
	p.mu.Unlock()
	return s.launch(r, p)
}

// core returns the core's play session and where its files are.
func (l *live) core() (id, base, file string) {
	l.stream.mu.Lock()
	defer l.stream.mu.Unlock()
	return l.stream.coreID, l.stream.base, l.stream.file
}

// release ends a live session and with it the core's stream.
func (s *Server) release(r *http.Request, l *live) {
	s.lives.remove(l)
	for p := s.plays.match(l.caller, l.plays); p != nil; p = s.plays.match(l.caller, l.plays) {
		s.plays.remove(p)
	}
	id, _, _ := l.core()
	_ = s.core(r, http.MethodDelete, "/videos/activeencodings", url.Values{"PlaySessionId": {id}, "DeviceId": {l.caller.DeviceID}}, nil, nil)
}

// plays reports whether a playback is of this session (for plays.match).
func (l *live) plays(p *play) bool { return p.live == l }

// refresh reads what is recorded. A stream that ended meanwhile (after a long
// pause) is started anew.
func (s *Server) refresh(r *http.Request, l *live) error {
	l.touch()
	_, _, file := l.core()
	body, code := s.fetch(r, l.stream, file)
	if code == http.StatusNotFound || code == http.StatusGone {
		if err := s.receive(r, l); err != nil {
			return err
		}
		l.restart()
		_, _, file = l.core()
		body, code = s.fetch(r, l.stream, file)
	}
	if code != http.StatusOK {
		return coreError(max(code, 500))
	}
	l.note(string(body), time.Now())
	return nil
}

// restart prepares for a new stream of the core, which counts from 0 again.
func (l *live) restart() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n := len(l.list); n > 0 {
		l.shift, l.cut = l.list[n-1].number+1, true
	}
}

// note takes over the core's playlist.
func (l *live) note(playlist string, now time.Time) {
	if !strings.Contains(playlist, "#EXTINF:") {
		return // nothing yet
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	known := map[int]piece{}
	end, last := 0.0, -1
	for _, p := range l.list {
		known[p.number], end, last = p, p.end(), p.number
	}
	if l.cut { // the time in between is missing: the new stream's end is now
		end = max(end, now.Sub(l.began).Seconds()-length(playlist))
	}
	var list []piece
	next := piece{number: l.shift}
	for _, line := range strings.Split(playlist, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"):
			n, _ := strconv.Atoi(line[len("#EXT-X-MEDIA-SEQUENCE:"):])
			next.number = l.shift + n
		case line == "#EXT-X-DISCONTINUITY":
			next.discontinued = true
		case strings.HasPrefix(line, "#EXTINF:"):
			value, _, _ := strings.Cut(line[len("#EXTINF:"):], ",")
			next.dur, _ = strconv.ParseFloat(value, 64)
		case line == "" || line[0] == '#':
		default:
			file, _, _ := strings.Cut(line, "?")
			next.file = file[strings.LastIndexByte(file, '/')+1:]
			if old, ok := known[next.number]; ok {
				next.start, next.discontinued = old.start, old.discontinued
			} else {
				next.start = end
				if l.cut {
					next.discontinued, l.cut = true, false
				} else if last >= 0 && next.number > last+1 { // gone before anyone looked
					next.start += float64(next.number-last-1) * next.dur
				}
			}
			end, last = next.end(), next.number
			list = append(list, next)
			next = piece{number: next.number + 1}
		}
	}
	if len(list) == 0 {
		return
	}
	l.list = list
	// The newest picture is not from the future, which says when the recording
	// began at the latest. The estimate gets better with every look.
	if began := now.Add(-seconds(end)); l.began.IsZero() || began.Before(l.began) {
		l.began = began
	}
}

// length adds up a playlist's segments, in seconds.
func length(playlist string) (sum float64) {
	for _, line := range strings.Split(playlist, "\n") {
		if value, ok := strings.CutPrefix(line, "#EXTINF:"); ok {
			value, _, _ = strings.Cut(value, ",")
			n, _ := strconv.ParseFloat(value, 64)
			sum += n
		}
	}
	return sum
}

func seconds(f float64) time.Duration { return time.Duration(f * float64(time.Second)) }

// recorded returns the recording's begin and the range that can be played.
func (l *live) recorded() (began time.Time, from, to float64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	began = l.began
	if began.IsZero() {
		began = l.created
	}
	if n := len(l.list); n > 0 {
		from, to = l.list[0].start, l.list[n-1].end()
	}
	return began, from, to
}

// --- answers -----------------------------------------------------------------

// recorder describes the recording: apps seek within its offsets.
func (l *live) recorder() *node {
	began, from, to := l.recorded()
	return el("TranscodeSession").set("key", "/transcode/sessions/"+l.id).set("throttled", false).set("complete", false).set("progress", -1).set("size", -1).
		set("speed", 1).set("error", false).set("duration", 7200000).set("context", "static").set("videoDecision", "copy").set("audioDecision", "copy").
		set("protocol", "hls").set("container", "mpegts").set("videoCodec", "*").set("audioCodec", "*").set("audioChannels", 2).
		set("transcodeHwRequested", false).set("transcodeHwFullPipeline", false).
		set("timeStamp", stamp(began)).set("maxOffsetAvailable", to).set("minOffsetAvailable", from)
}

// stamp writes a time as seconds with fractions.
func stamp(t time.Time) float64 { return float64(t.UnixMilli()) / 1000 }

// liveNode is the item an app plays. Its streams are what a conversion sends:
// what the channel itself sends is only known to the core. Its times are the
// programme's: Plex Web offers to watch from its start when the recording
// reaches back that far.
func (s *Server) liveNode(l *live) *node {
	begins, ends := l.created, l.created.Add(5*time.Minute)
	if a := l.airing; a != nil {
		begins, ends = *a.StartDate, *a.EndDate
	}
	id := func(what string) string { return text(s.ids.brief("live:" + l.id + what)) }
	part := el("Part").set("id", id("")).set("container", "mpegts").set("key", l.key()+"/"+url.PathEscape(l.session)+"/index.m3u8?offset=-1.000000").set("protocol", "hls").add(
		el("Stream").set("id", id(":v")).set("streamType", 1).set("codec", "h264").set("index", 0).set("displayTitle", "H.264").set("extendedDisplayTitle", "H.264"),
		el("Stream").set("id", id(":a")).set("streamType", 2).set("selected", true).set("codec", "aac").set("index", 1).set("channels", 2).
			set("displayTitle", "Unknown (AAC Stereo)").set("extendedDisplayTitle", "Unknown (AAC Stereo)"))
	media := el("Media").set("id", id("")).set("audioChannels", 2).set("audioCodec", "aac").set("videoCodec", "h264").set("container", "mpegts").
		set("channelIdentifier", s.channelKey(l.channel)).set("beginsAt", begins.Unix()).set("endsAt", ends.Unix()).
		set("onAir", true).set("origin", "livetv").set("protocol", "hls").set("uuid", l.id).add(part)
	n := &node{xml: "Video", json: "Metadata"}
	return n.set("ratingKey", id("")).set("guid", "plex://livetv/session/"+l.id).set("type", "clip").set("title", l.channel.Name).set("grandparentTitle", "Live TV").
		set("summary", "").set("index", 1).set("addedAt", l.created.Unix()).set("key", l.key()).set("live", true).add(media)
}

func (s *Server) operationNode(l *live) *node {
	id := l.operation(s)
	item := s.liveNode(l)
	item.all("Media")[0].add(l.recorder())
	item.add(l.recorder().one()) // where Plex Web reads it
	return el("MediaGrabOperation").set("rolling", true).set("mediaSubscriptionID", s.ids.brief("live:"+l.id)).set("mediaIndex", 0).set("id", id).
		set("key", "/media/grabbers/operations/"+url.PathEscape(id)).set("grabberIdentifier", "tv.plex.grabbers.hdhomerun").set("grabberProtocol", "livetv").
		set("percent", -1).set("currentSize", 0).set("deviceID", dvrKey).set("status", "inprogress").set("provider", epgID).add(item.one())
}

func (s *Server) handleLives(w http.ResponseWriter, r *http.Request) {
	c := container()
	want := pathVar(r, "id")
	for _, l := range s.lives.of(who(r)) {
		if want == "" || l.id == want {
			n := s.liveNode(l)
			n.all("Media")[0].add(l.recorder())
			c.add(n)
		}
	}
	if want != "" && len(c.kids) == 0 {
		fail(w, http.StatusNotFound)
		return
	}
	reply(w, r, c)
}

func (s *Server) handleOperations(w http.ResponseWriter, r *http.Request) {
	want := pathVar(r, "id")
	c := container()
	var hit *live
	for _, l := range s.lives.of(who(r)) {
		if want == "" || l.operation(s) == want {
			hit = l
			c.add(s.operationNode(l))
		}
	}
	switch {
	case want != "" && hit == nil:
		fail(w, http.StatusNotFound)
	case r.Method == http.MethodDelete:
		s.release(r, hit)
		done(w)
	default:
		reply(w, r, c)
	}
}
