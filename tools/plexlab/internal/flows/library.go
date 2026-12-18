package flows

import (
	"bytes"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"maps"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"plexlab/internal/tree"
)

func query(kv ...string) url.Values {
	q := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		q.Add(kv[i], kv[i+1])
	}
	return q
}

func init() {
	register("connect", "find, identify and probe the server", connect)
	register("browse", "libraries, paging, sorting, seasons and episodes", browse)
	register("detail", "everything a detail page needs", detail)
	register("formats", "XML and JSON answers carry the same data", formats)
	register("home", "hubs, search and continue watching", home)
	register("images", "every picture loads, also through the transcoder", images)
}

func connect(t *T) {
	anon := *t.C
	anon.Token = ""
	r, err := anon.Get(t, "/identity", nil)
	t.Need("CON-01", err == nil && r.Status == 200, "/identity answers without a token")
	id, err := tree.Parse(r.Body)
	t.Need("CON-01", err == nil && id.Str("machineIdentifier") != "", "/identity has a machineIdentifier")
	t.Check("CON-01", id.Str("version") != "", "/identity has a version")

	root := t.Tree("CON-04", "/")
	t.Check("CON-02", root.Str("machineIdentifier") == id.Str("machineIdentifier"), "/ and /identity name the same machineIdentifier")
	for _, f := range []string{"friendlyName", "myPlexSubscription", "ownerFeatures", "transcoderVideo", "transcoderAudio", "transcoderActiveVideoSessions",
		"transcoderVideoBitrates", "transcoderVideoQualities", "transcoderVideoResolutions", "updatedAt", "version", "platform"} {
		t.Check("CON-04", root.Has(f), "/ sends %s", f)
	}
	for _, path := range []string{"/library/sections", "/video/:/transcode/universal/decision", "/:/timeline"} {
		pre, err := anon.Do(t, http.MethodOptions, path, nil, map[string]string{"Origin": "https://app.plex.tv",
			"Access-Control-Request-Method": "GET", "Access-Control-Request-Headers": "x-plex-token,accept,x-plex-client-identifier"})
		if t.Check("CORS", err == nil && pre.Status/100 == 2, "preflight for %s succeeds without a token", path) {
			o := pre.Header.Get("Access-Control-Allow-Origin")
			t.Check("CORS", o == "https://app.plex.tv" || o == "*", "preflight for %s allows app.plex.tv (got %q)", path, o)
			h := strings.ToLower(pre.Header.Get("Access-Control-Allow-Headers"))
			t.Check("CORS", h == "*" || strings.Contains(h, "x-plex-token"), "preflight for %s allows X-Plex-Token", path)
		}
	}
	cross, err := t.C.Do(t, http.MethodGet, "/library/sections", nil, map[string]string{"Origin": "https://app.plex.tv"})
	t.Check("CORS", err == nil && cross.Header.Get("Access-Control-Allow-Origin") != "", "answers carry Access-Control-Allow-Origin")

	keys := map[string]bool{}
	for _, p := range t.Tree("CON-25", "/media/providers").Children["MediaProvider"] {
		for _, f := range p.Children["Feature"] {
			keys[f.Str("type")] = true
			if f.Str("type") == "content" && p.Str("identifier") == "com.plexapp.plugins.library" {
				t.Check("CON-25", len(f.Children["Directory"]) >= 3, "the content feature lists home and the libraries")
			}
		}
	}
	for _, k := range []string{"search", "match", "metadata", "content", "playqueue", "timeline", "promoted", "continuewatching"} {
		t.Check("CON-25", keys[k], "/media/providers offers feature %q", k)
	}
	missing, err := t.C.Get(t, "/library/metadata/99999999", nil)
	t.Check("MET-404", err == nil && missing.Status == 404, "an unknown item is 404")
}

// lib is what the flows play. Titles are found by external id, so that they
// may be localised.
type lib struct {
	movies, shows string // section keys
	show          *tree.Node
	byGuid        map[string]*tree.Node
}

func library(t *T) lib {
	l := lib{byGuid: map[string]*tree.Node{}}
	// A server may have more libraries than the lab's two: theirs are the
	// ones holding its titles. mediastorm lists its own lists first (titles
	// watched in the lab land in "My Movies"), its file libraries last: the
	// last library with the titles wins.
	var movies, shows map[string]*tree.Node
	for _, d := range t.Tree("LIB-01", "/library/sections").Children["Directory"] {
		kind, key, guids := d.Str("type"), d.Str("key"), map[string]*tree.Node{}
		for _, it := range t.Tree("LIB-02", "/library/sections/"+key+"/all", "includeGuids", "1").Items() {
			for _, g := range it.Children["Guid"] {
				guids[g.Str("id")] = it
			}
		}
		switch {
		case kind == "movie" && guids[bunny] != nil:
			l.movies, movies = key, guids
		case kind == "show" && guids[pioneer] != nil:
			l.shows, l.show, shows = key, guids[pioneer], guids
		}
	}
	maps.Copy(l.byGuid, movies)
	maps.Copy(l.byGuid, shows)
	t.Need("LIB-01", l.movies != "" && l.shows != "", "there is a movie and a show library with the lab's titles")
	return l
}

func (l lib) key(t *T, guid string) string {
	it := l.byGuid[guid]
	t.Need("LIB-02", it != nil, "the library has %s", guid)
	return "/library/metadata/" + it.Str("ratingKey")
}

const (
	bunny  = "tmdb://10378"  // MP4 H.264 AAC
	sintel = "tmdb://45745"  // two versions, many tracks
	steel  = "tmdb://133701" // DTS, bitmap subtitle

	pioneer = "tmdb://33050" // specials and two seasons
)

func keys(items []*tree.Node) string {
	var l []string
	for _, it := range items {
		l = append(l, it.Str("ratingKey"))
	}
	return strings.Join(l, ",")
}

func browse(t *T) {
	l := library(t)
	all := "/library/sections/" + l.movies + "/all"
	full := t.Tree("LIB-05", all)
	n := len(full.Items())
	t.Need("LIB-05", n >= 5, "the movie library has at least 5 titles (got %d)", n)
	t.Check("LIB-05", full.Int("size") == n, "size counts the items sent")

	for _, mode := range []string{"query", "header"} {
		pages(t, all, mode, full)
	}
	empty := t.Tree("LIB-09", all, "X-Plex-Container-Start", "0", "X-Plex-Container-Size", "0")
	t.Check("LIB-09", len(empty.Items()) == 0 && empty.Int("totalSize") == n, "a page of size 0 is empty and counts")
	beyond := t.Tree("LIB-09", all, "X-Plex-Container-Start", "500", "X-Plex-Container-Size", "50")
	t.Check("LIB-09", len(beyond.Items()) == 0, "a page behind the end is empty")

	byYear := t.Tree("LIB-sort", all, "sort", "year:desc").Items()
	t.Check("LIB-sort", sort.SliceIsSorted(byYear, func(i, j int) bool { return byYear[i].Int("year") > byYear[j].Int("year") }), "sort=year:desc sorts by year")
	only := t.Tree("LIB-filter", all, "year", "2010").Items()
	t.Check("LIB-filter", len(only) == 1 && only[0].Int("year") == 2010, "year=2010 finds one title")
	for _, sub := range []string{"/filters", "/sorts", "/firstCharacter", "/genre", "/year"} {
		d := t.Tree("LIB-meta", "/library/sections/"+l.movies+sub)
		t.Check("LIB-meta", len(d.Children["Directory"]) > 0, "%s lists something", sub)
	}
	seasons(t, l)
}

// pages reads a list page by page: no gaps, no repeats, totals on each page.
func pages(t *T, path, mode string, full *tree.Node) {
	n := len(full.Items())
	var got []string
	for start := 0; start < n; start += 2 {
		var kv []string
		extra := map[string]string{}
		if mode == "query" {
			kv = []string{"X-Plex-Container-Start", strconv.Itoa(start), "X-Plex-Container-Size", "2"}
		} else {
			extra["X-Plex-Container-Start"], extra["X-Plex-Container-Size"] = strconv.Itoa(start), "2"
		}
		r, err := t.C.Do(t, http.MethodGet, path, query(kv...), extra)
		t.Need("LIB-09", err == nil && r.Status == 200, "page at %d by %s answers", start, mode)
		p, err := tree.Parse(r.Body)
		t.Need("LIB-09", err == nil, "page by %s parses", mode)
		t.Check("LIB-09", p.Has("totalSize") && p.Int("totalSize") == n, "page by %s has totalSize %d (got %q)", mode, n, p.Str("totalSize"))
		t.Check("LIB-09", p.Has("offset") && p.Int("offset") == start, "page by %s has offset %d (got %q)", mode, start, p.Str("offset"))
		t.Check("LIB-09", r.Header.Get("X-Plex-Container-Total-Size") == strconv.Itoa(n), "page by %s has the total size header", mode)
		for _, it := range p.Items() {
			got = append(got, it.Str("ratingKey"))
		}
	}
	t.Check("LIB-09", strings.Join(got, ",") == keys(full.Items()), "pages by %s add up to the whole list", mode)
}

func seasons(t *T, l lib) {
	show, base := l.show, "/library/metadata/"+l.show.Str("ratingKey")
	t.Check("LIB-13", show.Str("key") == base+"/children", "a show's key points at its seasons (got %q)", show.Str("key"))
	list := t.Tree("LIB-13", base+"/children", "excludeAllLeaves", "1", "libraryHubsOnly", "1", "includeFoo", "1").Items()
	var idx []string
	total, numbered := 0, 0
	for _, s := range list {
		if s.Int("index") > 0 {
			numbered++
		}
		idx = append(idx, s.Str("index"))
		t.Check("LIB-13", s.Str("type") == "season" && s.Str("parentRatingKey") == show.Str("ratingKey"), "season %s belongs to the show", s.Str("index"))
		eps := t.Tree("LIB-14", "/library/metadata/"+s.Str("ratingKey")+"/children").Items()
		total += len(eps)
		t.Check("LIB-14", len(eps) == s.Int("leafCount"), "season %s lists leafCount episodes (%d, %s)", s.Str("index"), len(eps), s.Str("leafCount"))
		last := 0
		for _, e := range eps {
			t.Check("LIB-14", e.Str("type") == "episode" && e.Str("parentIndex") == s.Str("index") && e.Str("grandparentTitle") == show.Str("title"), "episode %s names season and show", e.Str("index"))
			t.Check("LIB-14", e.Int("index") > last, "the episodes of season %s are in order", s.Str("index"))
			last = e.Int("index")
		}
		if s.Str("index") == "1" {
			// The lab's s01e05-e06 holds two episodes: two entries, one file.
			var nums []string
			for _, e := range eps {
				nums = append(nums, e.Str("index"))
			}
			t.Check("LIB-14", strings.Join(nums, ",") == "1,2,3,4,5,6", "season 1 lists a file with two episodes as two (got %v)", nums)
			if len(eps) == 6 {
				t.Check("LIB-14", eps[4].Str("duration") != "" && eps[4].Str("duration") == eps[5].Str("duration"), "both episodes of the file are as long as it (%s, %s)", eps[4].Str("duration"), eps[5].Str("duration"))
			}
		}
	}
	detail := t.Tree("LIB-13", base).Items()
	t.Need("LIB-13", len(detail) == 1, "the show has a detail page")
	for name, n := range map[string]*tree.Node{"listed": show, "detail page": detail[0]} {
		t.Check("LIB-13", n.Int("childCount") == len(list) && n.Int("seasonCount") == numbered, "the show %s counts %d seasons, %d besides specials (childCount %q, seasonCount %q)", name, len(list), numbered, n.Str("childCount"), n.Str("seasonCount"))
	}
	t.Check("LIB-13", strings.Join(idx, ",") == "0,1,2", "specials and two seasons, in order (got %v)", idx)
	leaves := t.Tree("LIB-14", base+"/allLeaves").Items()
	t.Check("LIB-14", len(leaves) == total && show.Int("leafCount") == total, "allLeaves, the seasons and leafCount agree (%d, %d, %s)", len(leaves), total, show.Str("leafCount"))
	eps := t.Tree("LIB-type", "/library/sections/"+l.shows+"/all", "type", "4").Items()
	t.Check("LIB-type", len(eps) == total, "type=4 lists all episodes (%d of %d)", len(eps), total)
}

func yes(n *tree.Node, name string) bool { v := n.Str(name); return v == "1" || v == "true" }

func detail(t *T) {
	l := library(t)
	for _, g := range []string{bunny, sintel, steel} {
		items := t.Tree("MET-01", l.key(t, g), "checkFiles", "1", "includeExtras", "1", "includeRelated", "1", "includeChapters", "1", "includeMarkers", "1", "includeOnDeck", "1").Items()
		t.Need("MET-01", len(items) == 1, "%s returns one item", g)
		it := items[0]
		for _, f := range []string{"title", "summary", "year", "duration", "thumb", "art", "guid", "addedAt", "type", "key", "ratingKey"} {
			t.Check("MET-01", it.Has(f), "%s has %s", g, f)
		}
		t.Need("MET-05", len(it.Children["Media"]) > 0, "%s has Media", g)
		for _, m := range it.Children["Media"] {
			for _, f := range []string{"id", "duration", "width", "height", "videoResolution", "videoCodec", "audioCodec", "container", "bitrate"} {
				t.Check("MET-05", m.Has(f), "%s Media has %s", g, f)
			}
			for _, p := range m.Children["Part"] {
				t.Check("MET-02", yes(p, "exists") && yes(p, "accessible"), "%s: checkFiles=1 reports exists and accessible", g)
				t.Check("MET-05", strings.HasPrefix(p.Str("key"), "/library/parts/"), "%s: the part has a key", g)
				kinds, selected := map[string]int{}, 0
				for _, s := range p.Children["Stream"] {
					kinds[s.Str("streamType")]++
					t.Check("MET-09", s.Has("id") && s.Has("codec") && s.Has("displayTitle"), "%s: stream has id, codec, displayTitle", g)
					if s.Str("streamType") == "2" && yes(s, "selected") {
						selected++
					}
				}
				t.Check("MET-09", kinds["1"] == 1 && kinds["2"] >= 1, "%s: one video and some audio streams", g)
				t.Check("MET-09", selected == 1, "%s: exactly one audio stream is selected (got %d)", g, selected)
			}
		}
	}
	two := t.Tree("MET-ids", l.key(t, bunny)+","+strings.TrimPrefix(l.key(t, sintel), "/library/metadata/")).Items()
	t.Check("MET-ids", len(two) == 2, "two ids in one request return two items")
	one, again := t.Tree("MET-07", l.key(t, sintel)).Items(), t.Tree("MET-07", l.key(t, sintel)).Items()
	t.Check("MET-07", ids(one[0]) == ids(again[0]), "media, part and stream ids do not change between requests")
	chap := t.Tree("MET-chap", l.key(t, bunny), "includeChapters", "1").Items()[0]
	t.Check("MET-chap", len(chap.Children["Chapter"]) == 5, "Big Buck Bunny has its 5 chapters (got %d)", len(chap.Children["Chapter"]))
}

func ids(it *tree.Node) string {
	var l []string
	for _, m := range it.Children["Media"] {
		l = append(l, "m"+m.Str("id"))
		for _, p := range m.Children["Part"] {
			l = append(l, "p"+p.Str("id"))
			for _, s := range p.Children["Stream"] {
				l = append(l, "s"+s.Str("id"))
			}
		}
	}
	return strings.Join(l, ",")
}

// formats asks for the same data as XML and as JSON: both must have the same
// items with the same values.
func formats(t *T) {
	l := library(t)
	for _, path := range []string{"/library/sections", "/library/sections/" + l.movies + "/all", l.key(t, sintel), "/hubs/promoted", "/media/providers"} {
		var n [2]*tree.Node
		for i, accept := range []string{"application/xml", "application/json"} {
			r, err := t.C.Do(t, http.MethodGet, path, nil, map[string]string{"Accept": accept})
			t.Need("CON-16", err == nil && r.Status == 200, "%s as %s answers", path, accept)
			b := bytes.TrimSpace(r.Body)
			t.Need("CON-16", len(b) > 0 && b[0] == "<{"[i], "%s obeys Accept: %s", path, accept)
			ct := r.Header.Get("Content-Type")
			t.Check("CON-16", strings.Contains(ct, strings.TrimPrefix(accept, "application/")), "%s as %s has that Content-Type (got %q)", path, accept, ct)
			n[i], err = tree.Parse(b)
			t.Need("CON-16", err == nil, "%s as %s parses", path, accept)
		}
		x, j := n[0], n[1]
		t.Check("CON-16", x.Str("size") == j.Str("size"), "%s: size is the same in both formats", path)
		xi, ji := x.Items(), j.Items()
		if !t.Check("CON-16", len(xi) == len(ji), "%s: the same number of items in both formats (%d, %d)", path, len(xi), len(ji)) {
			continue
		}
		for i := range xi {
			for k := range xi[i].Attrs {
				t.Check("CON-16", same(xi[i].Str(k), ji[i].Str(k)), "%s: %s is the same in both formats (%q, %q)", path, k, xi[i].Str(k), ji[i].Str(k))
			}
		}
	}
	plain, err := t.C.Do(t, http.MethodGet, "/library/sections", nil, map[string]string{"Accept": ""})
	t.Check("CON-16", err == nil && bytes.HasPrefix(bytes.TrimSpace(plain.Body), []byte("<")), "without Accept the answer is XML")
}

func same(x, j string) bool {
	if x == j {
		return true
	}
	a, err1 := strconv.ParseFloat(x, 64)
	b, err2 := strconv.ParseFloat(j, 64)
	return err1 == nil && err2 == nil && a-b < 0.01 && b-a < 0.01
}

func index(list []string, v string) int {
	for i, x := range list {
		if x == v {
			return i
		}
	}
	return -1
}

func home(t *T) {
	l := library(t)
	for _, path := range []string{"/hubs", "/hubs/promoted", "/hubs/sections/" + l.movies, "/hubs/sections/" + l.shows} {
		hubs := t.Tree("HUB-01", path, "count", "12", "includeEmpty", "0").Children["Hub"]
		t.Need("HUB-01", len(hubs) > 0, "%s has hubs", path)
		seen := map[string]bool{}
		for _, h := range hubs {
			for _, f := range []string{"hubIdentifier", "title", "type", "size", "key"} {
				t.Check("HUB-01", h.Has(f), "%s: every hub has %s", path, f)
			}
			id := h.Str("hubIdentifier")
			t.Check("HUB-01", !seen[id], "%s: hub identifiers are unique (%s)", path, id)
			seen[id] = true
			t.Check("HUB-01", len(h.Items()) == h.Int("size"), "%s: hub %s has size items", path, id)
		}
		more := t.Tree("HUB-03", hubs[0].Str("key"), "X-Plex-Container-Start", "0", "X-Plex-Container-Size", "1")
		t.Check("HUB-03", more.Has("totalSize"), "%s: the list behind a hub has totalSize", path)
	}
	// The rows are the real server's, in its order, and a row lists what
	// the list behind it lists (a random row in any order).
	rows := map[string][]string{
		"/hubs":                      {"home.continue", "home.ondeck", "home.movies.recent", "home.television.recent", "home.music.recent", "home.photos.recent", "home.videos.recent", "home.playlists"},
		"/hubs/sections/" + l.movies: {"movie.inprogress", "movie.recentlyreleased", "movie.recentlyadded", "movie.genre", "movie.by.actor.or.director", "movie.topunwatched", "movie.recentlyviewed"},
		"/hubs/sections/" + l.shows:  {"tv.inprogress", "tv.recentlyaired", "tv.recentlyadded", "tv.startwatching", "tv.rediscover", "tv.toprated", "tv.recentlyviewed"},
	}
	for _, path := range []string{"/hubs", "/hubs/sections/" + l.movies, "/hubs/sections/" + l.shows} {
		at := -1
		for _, h := range t.Tree("HUB-rows", path, "count", "50", "includeEmpty", "1").Children["Hub"] {
			row := strings.TrimPrefix(h.Str("context"), "hub.")
			i := index(rows[path], row)
			t.Check("HUB-rows", i > at, "%s: %s is a row of the real server, in its order", path, row)
			at = max(at, i)
			if !strings.HasPrefix(h.Str("key"), "/library/sections/") || h.Str("more") == "1" {
				continue
			}
			var got, want []string
			for _, m := range h.Items() {
				got = append(got, m.Str("ratingKey"))
			}
			for _, m := range t.Tree("HUB-rows", h.Str("key")).Items() {
				want = append(want, m.Str("ratingKey"))
			}
			if h.Str("random") == "1" {
				sort.Strings(got)
				sort.Strings(want)
			}
			t.Check("HUB-rows", strings.Join(got, ",") == strings.Join(want, ","), "%s: row %s lists what its list lists (%v, %v)", path, row, got, want)
		}
	}
	for _, q := range []string{"sintel", "Sin"} {
		found := false
		for _, h := range t.Tree("HUB-search", "/hubs/search", "query", q, "limit", "10").Children["Hub"] {
			found = found || strings.Contains(","+keys(h.Items())+",", ","+l.byGuid[sintel].Str("ratingKey")+",")
		}
		t.Check("HUB-search", found, "search for %q finds Sintel", q)
	}
	for _, h := range t.Tree("HUB-search", "/hubs/search", "query", "zzqqxx", "limit", "10").Children["Hub"] {
		t.Check("HUB-search", len(h.Items()) == 0, "a senseless search finds nothing")
	}
}

func images(t *T) {
	l := library(t)
	refs := map[string]bool{}
	var walk func(*tree.Node)
	walk = func(n *tree.Node) {
		for _, f := range []string{"thumb", "art", "parentThumb", "grandparentThumb", "grandparentArt", "composite"} {
			if v := n.Str(f); strings.HasPrefix(v, "/") {
				refs[v] = true
			}
		}
		for _, c := range n.Children {
			for _, e := range c {
				walk(e)
			}
		}
	}
	for _, p := range []string{"/library/sections", "/library/sections/" + l.movies + "/all", "/library/sections/" + l.shows + "/all", "/hubs/promoted"} {
		walk(t.Tree("IMG-01", p))
	}
	t.Need("IMG-01", len(refs) > 5, "lists name pictures (%d)", len(refs))
	for ref := range refs {
		r, err := t.C.Do(t, http.MethodGet, ref, nil, map[string]string{"Accept": "image/*,*/*"})
		if t.Check("IMG-01", err == nil && r.Status == 200, "%s loads", ref) {
			_, _, err = image.DecodeConfig(bytes.NewReader(r.Body))
			t.Check("IMG-01", err == nil, "%s is a picture (%v, %s)", ref, err, r.Header.Get("Content-Type"))
		}
	}
	for _, size := range [][2]int{{200, 300}, {640, 960}} {
		// Apps load pictures by plain URL: the token is in the query.
		q := query("width", strconv.Itoa(size[0]), "height", strconv.Itoa(size[1]), "minSize", "1", "upscale", "1", "url", l.byGuid[sintel].Str("thumb"), "X-Plex-Token", t.C.Token)
		r, err := bare(t, t.C.URL("/photo/:/transcode", q))
		if !t.Check("IMG-02", err == nil && r.Status == 200, "the photo transcoder answers for %v", size) {
			continue
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(r.Body))
		t.Check("IMG-02", err == nil && cfg.Width >= size[0]-2 && cfg.Height >= size[1]-2 && (cfg.Width <= size[0]+2 || cfg.Height <= size[1]+2),
			"minSize=1 covers %v tightly (got %dx%d, %v)", size, cfg.Width, cfg.Height, err)
	}
}
