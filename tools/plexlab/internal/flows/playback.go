package flows

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"plexlab/internal/frame"
	"plexlab/internal/plex"
	"plexlab/internal/tree"
)

func init() {
	register("direct", "direct play: ranges, right file, right second", direct)
	register("hls", "HLS conversion: picture, audio track, seeking", hls)
	register("dash", "DASH conversion", dash)
	register("burn", "a bitmap subtitle is burned into the picture", burn)
	register("failures", "titles and requests that cannot play", failures)
	register("progress", "timeline, resume, watched state", progress)
	register("playqueue", "play queues and the next episode", playqueue)
}

// bare fetches a URL the way a platform's media player does: without any of
// the app's headers, so the URL alone must authorise (AUT-08).
func bare(t *T, u string) (*plex.Response, error) {
	ctx, cancel := context.WithTimeout(t, 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	return &plex.Response{Status: res.StatusCode, Header: res.Header, Body: body, URL: u}, err
}

const directMP4 = "add-direct-play-profile(type=videoProfile&container=mp4&videoCodec=h264&audioCodec=aac)"

func direct(t *T) {
	l := library(t)
	d := t.Tree("PLY-01", "/video/:/transcode/universal/decision", "path", l.key(t, bunny), "mediaIndex", "0", "partIndex", "0", "protocol", "http",
		"directPlay", "1", "directStream", "1", "hasMDE", "1", "location", "lan", "session", t.Session(), "X-Plex-Client-Profile-Extra", directMP4)
	// With hasMDE=1 the real server only sends mdeDecisionCode here.
	t.Check("PLY-01", d.Int("mdeDecisionCode") == 1000, "an MP4 with H.264 and AAC plays directly (mde %s %s)", d.Str("mdeDecisionCode"), d.Str("mdeDecisionText"))
	items := d.Items()
	t.Need("PLY-02", len(items) == 1 && items[0].First("Media").First("Part") != nil, "the decision names the part")
	part := items[0].First("Media").First("Part")
	t.Check("PLY-02", part.Str("decision") == "directplay", "the part's decision is directplay (got %q)", part.Str("decision"))

	u := t.C.URL(part.Str("key"), query("X-Plex-Token", t.C.Token))
	ask := func(method, rng string) (*http.Response, []byte) {
		req, _ := http.NewRequestWithContext(t, method, u, nil)
		if rng != "" {
			req.Header.Set("Range", rng)
		}
		res, err := http.DefaultClient.Do(req)
		t.Need("PLY-range", err == nil, "%s part %s answers (%v)", method, rng, err)
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		t.Need("PLY-range", err == nil, "%s part %s arrives whole (%v)", method, rng, err)
		return res, b
	}
	head, _ := ask(http.MethodHead, "")
	size := head.ContentLength
	t.Need("PLY-range", head.StatusCode == 200 && size > 0, "HEAD on the part gives its length (%d, %d)", head.StatusCode, size)
	t.Check("PLY-range", head.Header.Get("Accept-Ranges") == "bytes", "the part accepts ranges")
	t.Check("PLY-range", strings.HasPrefix(head.Header.Get("Content-Type"), "video/"), "the part has a video Content-Type (got %q)", head.Header.Get("Content-Type"))

	whole, data := ask(http.MethodGet, "")
	t.Need("PLY-range", whole.StatusCode == 200 && int64(len(data)) == size, "the whole file arrives (%d of %d)", len(data), size)
	t.Check("PLY-range", string(data[4:8]) == "ftyp", "the part is the MP4 itself")
	for _, r := range []struct {
		header  string
		from, n int64
	}{{"bytes=0-65535", 0, 65536}, {fmt.Sprintf("bytes=%d-%d", size/2, size/2+999), size / 2, 1000}, {fmt.Sprintf("bytes=%d-", size-500), size - 500, 500}, {"bytes=-500", size - 500, 500}} {
		res, b := ask(http.MethodGet, r.header)
		want := fmt.Sprintf("bytes %d-%d/%d", r.from, r.from+r.n-1, size)
		t.Check("PLY-range", res.StatusCode == 206, "range %s is 206 (got %d)", r.header, res.StatusCode)
		t.Check("PLY-range", res.Header.Get("Content-Range") == want, "range %s has Content-Range %q (got %q)", r.header, want, res.Header.Get("Content-Range"))
		t.Check("PLY-range", bytes.Equal(b, data[r.from:r.from+r.n]), "range %s has the file's bytes", r.header)
	}
	bad, _ := ask(http.MethodGet, fmt.Sprintf("bytes=%d-", size+10))
	t.Check("PLY-range", bad.StatusCode == 416, "a range behind the end is 416 (got %d)", bad.StatusCode)

	img, err := frame.Decode(t, data, 83)
	if t.Check("PLY-pic", err == nil, "the file decodes (%v)", err) {
		s, err := frame.Second(img)
		t.Check("PLY-pic", err == nil && s == 83, "second 83 shows 83 (got %d, %v)", s, err)
	}
}

// conversion is a decided universal transcode.
type conversion struct {
	t       *T
	session string
	start   string // URL of the manifest

	decision *tree.Node
}

func convert(t *T, path, protocol string, set map[string]string) *conversion {
	s := t.Session()
	q := query("path", path, "mediaIndex", "0", "partIndex", "0", "protocol", protocol, "hasMDE", "1", "fastSeek", "1", "directPlay", "0", "directStream", "1",
		"directStreamAudio", "1", "subtitleSize", "100", "audioBoost", "100", "location", "lan", "mediaBufferSize", "102400", "session", s, "copyts", "1",
		"maxVideoBitrate", "1500", "videoResolution", "854x480", "X-Plex-Session-Identifier", s, "X-Plex-Token", t.C.Token)
	for k, v := range t.C.App.Headers { // players send no headers: all in the URL
		q.Set(k, v)
	}
	for k, v := range set {
		if q.Set(k, v); v == "" {
			q.Del(k)
		}
	}
	r, err := t.C.Get(t, "/video/:/transcode/universal/decision", q)
	t.Need("PLY-20", err == nil && r.Status == 200, "the conversion's decision answers 200")
	d, err := tree.Parse(r.Body)
	t.Need("PLY-20", err == nil && d.Int("generalDecisionCode") == 1001, "the conversion is possible (%s)", d.Str("generalDecisionText"))
	ext := map[string]string{"hls": "m3u8", "dash": "mpd"}[protocol]
	return &conversion{t: t, session: s, decision: d, start: t.C.URL("/video/:/transcode/universal/start."+ext, q)}
}

func (c *conversion) stop() {
	r, err := c.t.C.Get(c.t, "/video/:/transcode/universal/stop", query("session", c.session))
	c.t.Check("SES-stop", err == nil && r.Status == 200, "stop answers 200")
}

type segment struct {
	url      string
	duration float64
}

// playlist reads an HLS playlist and resolves its URLs.
func playlist(t *T, u string) (variants []string, segs []segment, err error) {
	r, err := bare(t, u)
	if err != nil {
		return nil, nil, err
	}
	if r.Status != 200 || !bytes.HasPrefix(r.Body, []byte("#EXTM3U")) {
		return nil, nil, fmt.Errorf("status %d: %.200s", r.Status, r.Body)
	}
	base, _ := url.Parse(u)
	variant, dur := false, 0.0
	for sc := bufio.NewScanner(bytes.NewReader(r.Body)); sc.Scan(); {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "#EXT-X-STREAM-INF"):
			variant = true
		case strings.HasPrefix(line, "#EXTINF:"):
			dur, _ = strconv.ParseFloat(strings.Split(strings.TrimPrefix(line, "#EXTINF:"), ",")[0], 64)
		case line == "" || strings.HasPrefix(line, "#"):
		default:
			ref, err := base.Parse(line)
			if err != nil {
				return nil, nil, err
			}
			if variant {
				variants = append(variants, ref.String())
			} else {
				segs = append(segs, segment{ref.String(), dur})
			}
			variant = false
		}
	}
	return variants, segs, nil
}

// open follows the master playlist to the segment list.
func (c *conversion) open() []segment {
	vars, segs, err := playlist(c.t, c.start)
	c.t.Need("SES-01", err == nil, "start.m3u8 loads without headers (%v)", err)
	if len(vars) > 0 {
		_, segs, err = playlist(c.t, vars[0])
		c.t.Need("SES-01", err == nil, "the variant playlist loads without headers (%v)", err)
	}
	c.t.Need("SES-02", len(segs) > 1, "the playlist has segments")
	return segs
}

// watch loads the segment at a position and checks picture and sound.
func (c *conversion) watch(segs []segment, at, track int) {
	t := c.t
	pos, i := 0.0, 0
	for i < len(segs)-1 && pos+segs[i].duration <= float64(at) {
		pos += segs[i].duration
		i++
	}
	end := pos + segs[i].duration
	r, err := bare(t, segs[i].url)
	t.Need("SES-03", err == nil && r.Status == 200 && len(r.Body) > 0, "the segment at second %d loads without headers (%v)", at, err)
	img, err := frame.Decode(t, r.Body, 0)
	if t.Check("PLY-pic", err == nil, "the segment at second %d decodes (%v)", at, err) {
		s, err := frame.Second(img)
		t.Check("PLY-pic", err == nil && s >= int(pos)-1 && s <= int(end)+1, "the picture at %d shows second %.0f to %.0f (got %d, %v)", at, pos, end, s, err)
	}
	got, err := frame.AudioTrack(t, r.Body)
	t.Check("PLY-audio", err == nil && got == track, "audio track %d plays at second %d (got %d, %v)", track, at, got, err)
}

// choose selects the audio or subtitle track of a part, as the apps do. The
// choice is stored on the server and applies to the next decision; parameters
// of the decision itself do not select a track.
func choose(t *T, part, kind, id string) {
	r, err := t.C.Do(t, http.MethodPut, "/library/parts/"+part, query(kind+"StreamID", id, "allParts", "1"), nil)
	t.Need("PLY-select", err == nil && r.Status == 200, "PUT part %sStreamID answers 200", kind)
}

// version returns the index of the version with that height, its part id and
// its streams of one kind.
func version(t *T, path, height, kind string) (index int, part string, streams []*tree.Node) {
	for i, m := range t.Tree("MET-05", path).Items()[0].Children["Media"] {
		if height != "" && m.Str("height") != height {
			continue
		}
		for _, s := range m.First("Part").Children["Stream"] {
			if s.Str("streamType") == kind {
				streams = append(streams, s)
			}
		}
		return i, m.First("Part").Str("id"), streams
	}
	t.Need("MET-05", false, "%s has a version with height %s", path, height)
	return 0, "", nil
}

func selected(streams []*tree.Node) string {
	for _, s := range streams {
		if yes(s, "selected") {
			return s.Str("id")
		}
	}
	return ""
}

func hls(t *T) {
	l := library(t)
	c := convert(t, l.key(t, bunny), "hls", nil)
	segs := c.open()
	for _, at := range []int{0, 300, 40} { // seek forward, then back, in one session
		c.watch(segs, at, 0)
	}
	c.stop()

	path := l.key(t, sintel)
	v, part, audio := version(t, path, "1080", "2")
	t.Need("PLY-audio", len(audio) == 3, "the 1080p version has three audio tracks (got %d)", len(audio))
	for _, n := range []int{1, 2, 0} {
		choose(t, part, "audio", audio[n].Str("id"))
		_, _, now := version(t, path, "1080", "2")
		t.Check("PLY-select", selected(now) == audio[n].Str("id"), "the detail page shows audio track %d as selected", n)
		c = convert(t, path, "hls", map[string]string{"mediaIndex": strconv.Itoa(v)})
		c.watch(c.open(), 60, n)
		c.stop()
	}
	c = convert(t, l.key(t, bunny), "hls", map[string]string{"offset": "200"})
	c.watch(c.open(), 200, 0)
	c.stop()
}

func dash(t *T) {
	if t.C.App.Name != "web" {
		t.Skip("the real server offers DASH only to apps with a DASH profile")
	}
	l := library(t)
	// Browsers refuse headers and segments that other players forgive, and the
	// codecs decide how a server makes them: every title, converted anew and
	// with its picture copied where that is possible.
	for _, id := range []string{bunny, sintel, steel, "tmdb://10331", "tmdb://653"} {
		path := l.key(t, id)
		for _, set := range []map[string]string{nil, {"maxVideoBitrate": "", "videoResolution": "", "offset": "60"}} {
			c := convert(t, path, "dash", set)
			at := 30
			if set != nil {
				at = 60
			}
			c.manifest(id, at)
			c.stop()
		}
	}
}

// manifest reads start.mpd and checks picture and sound at a position.
func (c *conversion) manifest(id string, at int) {
	t := c.t
	r, err := bare(t, c.start)
	t.Need("SES-dash", err == nil && r.Status == 200, "start.mpd loads without headers")
	m, err := tree.Parse(r.Body)
	t.Need("SES-dash", err == nil && m.Name == "MPD" && m.First("Period") != nil, "start.mpd is a DASH manifest with a period (%v)", err)
	sets := m.First("Period").Children["AdaptationSet"]
	t.Check("SES-dash", len(sets) >= 2, "video and audio are separate AdaptationSets")
	for _, a := range sets {
		codecs := map[string]bool{}
		for _, rep := range a.Children["Representation"] {
			codecs[strings.Split(rep.Str("codecs"), ".")[0]] = true
		}
		t.Check("SES-09", len(codecs) == 1, "an AdaptationSet has one codec (%v)", codecs)
		c.track(a, id, at)
	}
}

// track loads a DASH track's header and one segment.
func (c *conversion) track(set *tree.Node, id string, at int) {
	t := c.t
	rep, tmpl := set.First("Representation"), set.First("SegmentTemplate")
	if tmpl == nil {
		tmpl = rep.First("SegmentTemplate")
	}
	t.Need("SES-dash", tmpl != nil, "the track has a segment template")
	base, _ := url.Parse(c.start)
	load := func(name string, n int) []byte {
		name = strings.NewReplacer("$RepresentationID$", rep.Str("id"), "$Number$", strconv.Itoa(n)).Replace(name)
		u, err := base.Parse(name)
		t.Need("SES-dash", err == nil, "%s is a URL", name)
		r, err := bare(t, u.String())
		t.Need("SES-03", err == nil && r.Status == 200 && len(r.Body) > 0, "%s: %s loads without headers (%v)", id, name[strings.LastIndexByte(name, '/')+1:], statusOf(r, err))
		return r.Body
	}
	scale := max(tmpl.Int("timescale"), 1)
	n, from, to := 0, 0.0, 0.0
	if line := tmpl.First("SegmentTimeline"); line != nil {
		pos := 0
		for _, s := range line.Children["S"] {
			for k := 0; k <= s.Int("r") && (to == 0 || to <= float64(at)); k++ {
				if to > 0 {
					n++
				}
				from = float64(pos) / float64(scale)
				pos += s.Int("d")
				to = float64(pos) / float64(scale)
			}
		}
	} else {
		d := tmpl.Int("duration") / scale
		t.Need("SES-dash", d > 0, "segments have a duration")
		n = at / d
		from, to = float64(n*d), float64(n*d+d)
	}
	data := append(load(tmpl.Str("initialization"), 0), load(tmpl.Str("media"), n+tmpl.Int("startNumber"))...)
	if strings.HasPrefix(rep.Str("mimeType"), "audio") {
		got, err := frame.AudioTrack(t, data)
		t.Check("PLY-audio", err == nil && got >= 0, "%s: the sound at second %d decodes (%v)", id, at, err)
		return
	}
	img, err := frame.Decode(t, data, 0)
	if t.Check("PLY-pic", err == nil, "%s: the picture at second %d decodes (%v)", id, at, err) {
		s, err := frame.Second(img)
		t.Check("PLY-pic", err == nil && s >= int(from)-1 && s <= int(to)+1, "%s: the picture at %d shows second %.0f to %.0f (got %d, %v)", id, at, from, to, s, err)
	}
}

func burn(t *T) {
	l := library(t)
	path := l.key(t, steel)
	_, part, subs := version(t, path, "", "3")
	pgs := ""
	for _, s := range subs {
		if s.Str("codec") == "pgs" {
			pgs = s.Str("id")
		}
	}
	t.Need("PLY-sub", pgs != "", "Tears of Steel has its bitmap subtitle")
	for _, on := range []bool{true, false} {
		id := pgs
		if !on {
			id = "0"
		}
		choose(t, part, "subtitle", id)
		c := convert(t, path, "hls", map[string]string{"subtitles": "burn"})
		r, err := bare(t, c.open()[0].url)
		t.Need("SES-03", err == nil && r.Status == 200, "the first segment loads")
		img, err := frame.Decode(t, r.Body, 0.9)
		t.Need("PLY-pic", err == nil, "the segment decodes (%v)", err)
		t.Check("PLY-sub", frame.SubtitleBox(img) == on, "subtitle box in the picture: want %v", on)
		c.stop()
	}
}

func failures(t *T) {
	q := query("path", "/library/metadata/99999999", "mediaIndex", "0", "partIndex", "0", "protocol", "hls", "directPlay", "0", "directStream", "1", "session", t.Session(), "hasMDE", "1")
	r, err := t.C.Get(t, "/video/:/transcode/universal/decision", q)
	t.Need("PLY-03", err == nil, "a decision for an unknown title answers")
	t.Check("PLY-03", r.Status >= 400 && r.Status < 500, "a decision for an unknown title is 4xx (got %d)", r.Status)
	r, err = bare(t, t.C.URL("/video/:/transcode/universal/start.m3u8", q))
	t.Need("PLY-30", err == nil, "start for an unknown title answers")
	t.Check("PLY-30", r.Status >= 400 && r.Status < 500 && r.Header.Get("Retry-After") == "", "start for an unknown title is 4xx without Retry-After (got %d)", r.Status)
	for _, p := range []string{"/library/parts/99999999/0/file.mp4", "/does/not/exist"} {
		r, err = t.C.Get(t, p, nil)
		t.Check("MSC-404", err == nil && r.Status == 404, "%s is 404", p)
	}
}

func progress(t *T) {
	l := library(t)
	path := l.key(t, bunny)
	key := strings.TrimPrefix(path, "/library/metadata/")
	state := func() *tree.Node { return t.Tree("SES-state", path).Items()[0] }
	put := func(p string) {
		r, err := t.C.Get(t, p, query("identifier", "com.plexapp.plugins.library", "key", key))
		t.Need("SES-scrobble", err == nil && r.Status == 200, "%s answers 200", p)
	}
	put("/:/unscrobble")
	st := state()
	t.Check("SES-scrobble", st.Int("viewCount") == 0 && st.Int("viewOffset") == 0, "after unscrobble the title is unwatched")

	session := t.Session()
	send := func(st string, ms int) {
		at := strconv.Itoa(ms)
		r, err := t.C.Do(t, http.MethodGet, "/:/timeline", query("ratingKey", key, "key", path, "state", st, "time", at, "duration", "600000", "playbackTime", at, "hasMDE", "1"),
			map[string]string{"X-Plex-Session-Identifier": session})
		t.Need("SES-timeline", err == nil && r.Status == 200, "timeline %s answers 200", st)
		n, err := tree.Parse(r.Body)
		t.Need("SES-timeline", err == nil && n.Name == "MediaContainer", "timeline %s returns a MediaContainer (%v)", st, err)
	}
	send("playing", 1000)
	send("playing", 150000)
	listed := false
	for _, it := range t.Tree("SES-sessions", "/status/sessions").Items() {
		if it.Str("ratingKey") == key && it.First("Player").Str("machineIdentifier") == t.C.App.Headers["X-Plex-Client-Identifier"] {
			listed = true
			t.Check("SES-sessions", it.First("User") != nil && it.First("Player").Has("state"), "the session names its user and the player's state")
		}
	}
	t.Check("SES-sessions", listed, "the running title is in /status/sessions with this app as player")
	send("paused", 150000)
	send("stopped", 150000)
	off := state().Int("viewOffset")
	t.Check("SES-resume", off > 140000 && off < 160000, "the title resumes at 150 s (viewOffset %d)", off)
	found := false
	for _, h := range t.Tree("HUB-cw", "/hubs/continueWatching").Children["Hub"] {
		for _, it := range h.Items() {
			found = found || it.Str("ratingKey") == key && it.Int("viewOffset") == off
		}
	}
	t.Check("HUB-cw", found, "Continue Watching has the title with its position")
	put("/:/scrobble")
	st = state()
	t.Check("SES-scrobble", st.Int("viewCount") >= 1 && st.Int("viewOffset") == 0 && st.Has("lastViewedAt"), "after scrobble the title is watched and has no position (viewCount %s, viewOffset %s)", st.Str("viewCount"), st.Str("viewOffset"))
	put("/:/unscrobble")
	t.Check("SES-scrobble", state().Int("viewCount") == 0, "unscrobble resets it")
}

func playqueue(t *T) {
	l := library(t)
	eps := t.Tree("LIB-14", "/library/metadata/"+l.show.Str("ratingKey")+"/allLeaves").Items()
	var first, next *tree.Node
	for i, e := range eps {
		if e.Str("parentIndex") == "1" && e.Str("index") == "1" && i+1 < len(eps) {
			first, next = e, eps[i+1]
		}
	}
	t.Need("LIB-14", first != nil, "the show has S01E01 and an episode after it")
	id := t.Tree("CON-01", "/identity").Str("machineIdentifier")
	uri := "server://" + id + "/com.plexapp.plugins.library/library/metadata/" + first.Str("ratingKey")
	r, err := t.C.Do(t, http.MethodPost, "/playQueues", query("type", "video", "uri", uri, "continuous", "1", "repeat", "0", "shuffle", "0", "includeChapters", "1", "includeMarkers", "1"), nil)
	t.Need("PQ-01", err == nil && r.Status == 200, "a play queue is created")
	q, err := tree.Parse(r.Body)
	t.Need("PQ-01", err == nil, "the play queue parses")
	for _, f := range []string{"playQueueID", "playQueueSelectedItemID", "playQueueSelectedItemOffset", "playQueueSelectedMetadataItemID", "playQueueTotalCount", "playQueueVersion", "playQueueShuffled", "playQueueSourceURI"} {
		t.Check("PQ-02", q.Has(f), "the play queue has %s", f)
	}
	items := q.Items()
	t.Need("PQ-03", len(items) >= 2, "continuous=1 adds the following episodes (got %d)", len(items))
	sel := -1
	for i, it := range items {
		t.Check("PQ-03", it.Has("playQueueItemID"), "every queue item has playQueueItemID")
		if it.Str("playQueueItemID") == q.Str("playQueueSelectedItemID") {
			sel = i
		}
	}
	t.Need("PQ-02", sel >= 0 && items[sel].Str("ratingKey") == first.Str("ratingKey"), "the selected item is the one asked for")
	t.Check("PQ-03", sel+1 < len(items) && items[sel+1].Str("ratingKey") == next.Str("ratingKey"), "the next item is the next episode")
	season := true
	for _, it := range items {
		season = season && it.Str("parentIndex") == first.Str("parentIndex")
	}
	t.Check("PQ-03", season, "continuous=1 stops at the end of the season (no later season, no specials)")
	t.Check("MET-09", items[sel].First("Media").First("Part").First("Stream") != nil, "the selected item has its streams")
	again := t.Tree("PQ-01", "/playQueues/"+q.Str("playQueueID"), "window", "50")
	t.Check("PQ-01", keys(again.Items()) == keys(items), "the play queue reads back the same")
}
