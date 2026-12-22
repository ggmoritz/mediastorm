// Package faults tests the tests: a proxy in front of the real server that
// makes one known mistake. Each fault broke an official app somewhere (see
// PLEX_CLIENT_REQUIREMENTS.md). The flows have to fail on every one of them;
// a fault they pass is a gap in the lab.
package faults

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
)

// Fault is one mistake. Hooks that are nil leave the traffic alone.
type Fault struct {
	Name, Why string
	Flow      string // the flow that must notice it
	JSON      bool   // the mistake exists only in JSON answers
	// Answer replaces the request's answer completely when it returns true.
	Answer func(w http.ResponseWriter, r *http.Request) bool
	// Request changes the request before the real server sees it.
	Request func(r *http.Request)
	// Body changes a text answer.
	Body func(r *http.Request, body string) string
	// Header changes the answer's headers and status.
	Header func(r *http.Request, res *http.Response)
}

func has(r *http.Request, part string) bool { return strings.Contains(r.URL.Path, part) }

func drop(attr string) func(*http.Request, string) string {
	re := regexp.MustCompile(`"` + attr + `":("[^"]*"|[^,}\]]+),?|\s` + attr + `="[^"]*"`)
	return func(_ *http.Request, b string) string {
		return strings.ReplaceAll(re.ReplaceAllString(b, ""), ",}", "}")
	}
}

var counter atomic.Int64

// All is the list of faults. Those of "recording" need a server that records:
// run them with -url against the bridge.
var All = []Fault{
	{Name: "recording-unmarked", Why: "the guide offers to record what is recorded already", Flow: "recording", Body: drop("(?:grandparentS|s)ubscriptionID")},
	{Name: "recording-twice", Why: "one programme is recorded twice", Flow: "recording",
		Header: func(_ *http.Request, res *http.Response) {
			if res.StatusCode == http.StatusConflict {
				res.StatusCode, res.Status = http.StatusOK, "200 OK"
			}
		}},
	{Name: "recording-edit-ignored", Why: "a changed setting is not kept", Flow: "recording",
		Request: func(r *http.Request) {
			if r.Method == http.MethodPut && has(r, "/media/subscriptions/") {
				r.URL.RawQuery = ""
			}
		}},
	{Name: "recording-not-cancelled", Why: "a cancelled recording runs all the same", Flow: "recording",
		Answer: func(_ http.ResponseWriter, r *http.Request) bool {
			return r.Method == http.MethodDelete && has(r, "/media/grabbers/operations/")
		}},
	{Name: "recording-settings-ignored", Why: "the settings chosen at the start are lost", Flow: "recording",
		Request: func(r *http.Request) {
			if r.Method == http.MethodPost && r.URL.Path == "/media/subscriptions" {
				q := r.URL.Query()
				for k := range q {
					if strings.HasPrefix(k, "prefs[") {
						q.Del(k)
					}
				}
				r.URL.RawQuery = q.Encode()
			}
		}},
	{Name: "identity-needs-token", Why: "apps probe /identity before they have a token", Flow: "connect",
		Answer: func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path == "/identity" {
				w.WriteHeader(http.StatusUnauthorized)
				return true
			}
			return false
		}},
	{Name: "no-cors", Why: "Plex Web runs on another origin", Flow: "connect",
		Header: func(_ *http.Request, res *http.Response) {
			for k := range res.Header {
				if strings.HasPrefix(k, "Access-Control-") {
					res.Header.Del(k)
				}
			}
		}},
	{Name: "no-transcoder-flags", Why: "Plex Web then calls the server too weak", Flow: "connect", Body: drop("transcoderVideo")},
	{Name: "no-total-size", Why: "Plex Web removes a row without totalSize", Flow: "browse", Body: drop("totalSize")},
	{Name: "paging-ignored", Why: "long lists repeat or never end", Flow: "browse",
		Request: func(r *http.Request) {
			q := r.URL.Query()
			q.Del("X-Plex-Container-Start")
			q.Del("X-Plex-Container-Size")
			r.URL.RawQuery = q.Encode()
			r.Header.Del("X-Plex-Container-Start")
			r.Header.Del("X-Plex-Container-Size")
		}},
	{Name: "sort-ignored", Why: "the chosen order has no effect", Flow: "browse",
		Request: func(r *http.Request) {
			q := r.URL.Query()
			q.Del("sort")
			r.URL.RawQuery = q.Encode()
		}},
	{Name: "no-seasons", Why: "a show without seasons on Fire TV", Flow: "browse",
		Answer: func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Query().Has("libraryHubsOnly") {
				fmt.Fprint(w, `<MediaContainer size="0"></MediaContainer>`)
				return true
			}
			return false
		}},
	{Name: "no-check-files", Why: "Apple TV shows 'Unavailable Media'", Flow: "detail", Body: drop("accessible")},
	{Name: "no-resolution", Why: "TV apps fail with 'MediaVersion'", Flow: "detail", Body: drop("videoResolution")},
	{Name: "unstable-ids", Why: "a running session loses its version", Flow: "detail",
		Body: func(r *http.Request, b string) string {
			if !has(r, "/library/metadata/") {
				return b
			}
			re := regexp.MustCompile(`("Media":\[\{"id":)\d+|(<Media id=")\d+`)
			return re.ReplaceAllString(b, "${1}${2}"+strconv.FormatInt(counter.Add(1)+1000, 10))
		}},
	{Name: "xml-only", Why: "apps that ask for JSON cannot read it", Flow: "formats",
		Request: func(r *http.Request) { r.Header.Set("Accept", "application/xml") }},
	{Name: "hub-size-wrong", Why: "rows end early or show gaps", Flow: "home",
		Body: func(r *http.Request, b string) string {
			if !has(r, "/hubs") {
				return b
			}
			return regexp.MustCompile(`("hubIdentifier"[^{\[]*?"size":)\d+|(<Hub [^>]*?\ssize=")\d+`).ReplaceAllString(b, "${1}${2}99")
		}},
	{Name: "search-empty", Why: "search finds nothing", Flow: "home",
		Request: func(r *http.Request) {
			if has(r, "/hubs/search") {
				r.URL.RawQuery = "query=zzqqxx"
			}
		}},
	{Name: "broken-posters", Why: "grey tiles", Flow: "images",
		Answer: func(w http.ResponseWriter, r *http.Request) bool {
			if has(r, "/thumb/") {
				http.NotFound(w, r)
				return true
			}
			return false
		}},
	{Name: "photo-size-ignored", Why: "blurred or huge pictures", Flow: "images",
		Request: func(r *http.Request) {
			if has(r, "/photo/:/transcode") {
				q := r.URL.Query()
				q.Set("width", "100")
				q.Set("height", "150")
				r.URL.RawQuery = q.Encode()
			}
		}},
	{Name: "no-ranges", Why: "seeking in direct play restarts the film", Flow: "direct",
		Request: func(r *http.Request) {
			if has(r, "/library/parts/") {
				r.Header.Del("Range")
			}
		}},
	{Name: "never-direct-play", Why: "everything is converted needlessly", Flow: "direct",
		Request: func(r *http.Request) {
			if q := r.URL.Query(); q.Get("directPlay") == "1" {
				q.Set("directPlay", "0")
				r.URL.RawQuery = q.Encode()
			}
		}},
	{Name: "segments-need-headers", Why: "media players send no Plex headers", Flow: "hls",
		Answer: func(w http.ResponseWriter, r *http.Request) bool {
			if has(r, "/transcode/universal/session/") && r.Header.Get("X-Plex-Client-Identifier") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return true
			}
			return false
		}},
	{Name: "wrong-segment", Why: "after seeking the picture is elsewhere", Flow: "hls",
		Request: func(r *http.Request) {
			re := regexp.MustCompile(`/(\d{5})\.ts$`)
			if m := re.FindStringSubmatch(r.URL.Path); m != nil && m[1] > "00020" {
				n, _ := strconv.Atoi(m[1])
				r.URL.Path = strings.TrimSuffix(r.URL.Path, m[0]) + fmt.Sprintf("/%05d.ts", n+12)
			}
		}},
	{Name: "track-choice-ignored", Why: "the film stays in the first language", Flow: "hls",
		Answer: func(w http.ResponseWriter, r *http.Request) bool {
			return r.Method == http.MethodPut && has(r, "/library/parts/")
		}},
	{Name: "dash-mixed-codecs", Why: "Samsung refuses the manifest", Flow: "dash",
		Body: func(r *http.Request, b string) string {
			if !strings.HasSuffix(r.URL.Path, ".mpd") {
				return b
			}
			i := strings.Index(b, "<Representation")
			j := strings.Index(b[max(i, 0):], "</Representation>")
			if i < 0 || j < 0 {
				return b
			}
			rep := b[i : i+j+len("</Representation>")]
			other := regexp.MustCompile(`codecs="[^"]*"`).ReplaceAllString(rep, `codecs="hvc1.1.6.L93.90"`)
			return strings.Replace(b, rep, rep+other, 1)
		}},
	{Name: "subtitle-not-burned", Why: "bitmap subtitles are invisible", Flow: "burn",
		Request: func(r *http.Request) {
			if q := r.URL.Query(); q.Get("subtitleStreamID") != "" {
				q.Set("subtitleStreamID", "0")
				r.URL.RawQuery = q.Encode()
			}
		}},
	{Name: "unknown-title-500", Why: "apps retry forever", Flow: "failures",
		Header: func(r *http.Request, res *http.Response) {
			if res.StatusCode == http.StatusBadRequest {
				res.StatusCode = http.StatusServiceUnavailable
			}
		}},
	{Name: "timeline-ignored", Why: "no resume, no Continue Watching", Flow: "progress",
		Answer: func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path == "/:/timeline" {
				fmt.Fprint(w, `<MediaContainer size="0"></MediaContainer>`)
				return true
			}
			return false
		}},
	{Name: "scrobble-ignored", Why: "watched titles stay unwatched", Flow: "progress",
		Answer: func(w http.ResponseWriter, r *http.Request) bool { return r.URL.Path == "/:/scrobble" }},
	{Name: "queue-without-selected", Why: "iOS does not start", Flow: "playqueue", Body: drop("playQueueSelectedMetadataItemID")},
	{Name: "queue-single", Why: "no next episode", Flow: "playqueue",
		Request: func(r *http.Request) {
			if q := r.URL.Query(); q.Get("continuous") == "1" {
				q.Set("continuous", "0")
				r.URL.RawQuery = q.Encode()
			}
		}},
	{Name: "playlist-order-ignored", Why: "moved entries jump back", Flow: "lists",
		Answer: func(w http.ResponseWriter, r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/move") }},
	{Name: "playlist-smart-as-number", Why: "strict JSON readers drop the playlist", Flow: "lists", JSON: true,
		Body: func(_ *http.Request, b string) string { return strings.ReplaceAll(b, `"smart":false`, `"smart":0`) }},
	{Name: "rating-ignored", Why: "stars do not stick", Flow: "lists",
		Answer: func(w http.ResponseWriter, r *http.Request) bool { return r.URL.Path == "/:/rate" }},
	{Name: "removal-ignored", Why: "Continue Watching cannot be cleaned", Flow: "next",
		Answer: func(w http.ResponseWriter, r *http.Request) bool { return has(r, "/actions/removeFrom") }},
	{Name: "ondeck-as-list", Why: "the page of a show fails to open", Flow: "next", JSON: true,
		Body: func(_ *http.Request, b string) string {
			return regexp.MustCompile(`("OnDeck":\{[^{]*"Metadata":)(\{)`).ReplaceAllString(b, "${1}[],\"x\":{")
		}},
	{Name: "no-next-episode", Why: "a show disappears after each episode", Flow: "next",
		Body: func(r *http.Request, b string) string {
			if r.URL.Path != "/hubs/continueWatching" {
				return b
			}
			return regexp.MustCompile(`(ratingKey"?[:=]")\d+("[ ,]"?key"?[:=]"[^"]*"[ ,]"?parentRatingKey)`).ReplaceAllString(b, "${1}0${2}")
		}},
	{Name: "operators-ignored", Why: "filtered lists show everything", Flow: "filter",
		Request: func(r *http.Request) {
			q := r.URL.Query()
			for k := range q {
				if strings.HasPrefix(k, "year") {
					q.Del(k)
				}
			}
			r.URL.RawQuery = q.Encode()
		}},
	{Name: "no-filter-schema", Why: "the filter menu is empty", Flow: "filter", Body: drop("active")},
	{Name: "no-websocket", Why: "lists and positions never refresh", Flow: "events",
		Answer: func(w http.ResponseWriter, r *http.Request) bool {
			if has(r, "/websockets/") {
				w.WriteHeader(http.StatusNotFound)
				return true
			}
			return false
		}},
	{Name: "subtitle-needs-headers", Why: "media players send no Plex headers", Flow: "subtitles",
		Answer: func(w http.ResponseWriter, r *http.Request) bool {
			if has(r, "/library/streams/") && r.Header.Get("X-Plex-Client-Identifier") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return true
			}
			return false
		}},
	{Name: "live-no-window", Why: "live TV cannot be rewound", Flow: "livetv",
		Body: func(_ *http.Request, b string) string { return strings.ReplaceAll(b, "CaptureBuffer", "Buffer") }},
	{Name: "live-seek-ignored", Why: "rewinding live TV shows the present", Flow: "livetv",
		Request: func(r *http.Request) {
			q := r.URL.Query()
			if strings.HasPrefix(q.Get("path"), "/livetv/") && q.Has("offset") {
				q.Del("offset")
				r.URL.RawQuery = q.Encode()
			}
		}},
	{Name: "live-frozen", Why: "live TV repeats the same seconds", Flow: "livetv",
		Request: func(r *http.Request) {
			r.URL.Path = regexp.MustCompile(`/\d{5}\.ts$`).ReplaceAllString(r.URL.Path, "/00000.ts")
		}},
	{Name: "live-not-marked", Why: "apps show a seek bar instead of live controls", Flow: "livetv", Body: drop("live")},
	{Name: "live-no-provider", Why: "apps hide live TV", Flow: "livetv",
		Body: func(r *http.Request, b string) string {
			if r.URL.Path != "/media/providers" {
				return b
			}
			return strings.ReplaceAll(b, "tv.plex.providers.epg.", "tv.plex.providers.none.")
		}},
}

// Proxy serves upstream with one fault.
func Proxy(upstream string, f Fault) (http.Handler, error) {
	u, err := url.Parse(upstream)
	if err != nil {
		return nil, err
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(u)
			r.Out.Header.Del("Accept-Encoding")
		},
		ModifyResponse: func(res *http.Response) error {
			if f.Header != nil {
				f.Header(res.Request, res)
			}
			ct := res.Header.Get("Content-Type")
			if f.Body == nil || !strings.Contains(ct, "json") && !strings.Contains(ct, "xml") && !strings.Contains(ct, "dash") {
				return nil
			}
			b, err := io.ReadAll(res.Body)
			if err != nil {
				return err
			}
			res.Body.Close()
			b = []byte(f.Body(res.Request, string(b)))
			res.Body = io.NopCloser(bytes.NewReader(b))
			res.ContentLength = int64(len(b))
			res.Header.Set("Content-Length", strconv.Itoa(len(b)))
			return nil
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.Answer != nil && f.Answer(w, r) {
			return
		}
		if f.Request != nil {
			f.Request(r)
		}
		rp.ServeHTTP(w, r)
	}), nil
}
