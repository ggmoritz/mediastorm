package flows

import (
	"net/http"
	"strconv"
	"strings"

	"plexlab/internal/plex"
	"plexlab/internal/tree"
)

func init() {
	register("lists", "playlists, collections and ratings", lists)
	register("next", "Continue Watching, the next episode, the watched rule", next)
	register("filter", "filters, letters, search and tabs of a library", filter)
}

// do sends a request that changes something and returns the parsed answer.
func (t *T) do(id, method, path string, status int, kv ...string) *tree.Node {
	r, err := t.C.Do(t, method, path, query(kv...), nil)
	t.Need(id, err == nil && r.Status == status, "%s %s answers %d (got %s)", method, path, status, statusOf(r, err))
	if len(r.Body) == 0 {
		return &tree.Node{}
	}
	n, err := tree.Parse(r.Body)
	t.Need(id, err == nil, "%s %s parses (%v)", method, path, err)
	return n
}

func statusOf(r *plex.Response, err error) string {
	if err != nil {
		return err.Error()
	}
	return strconv.Itoa(r.Status)
}

// uri names library items the way apps hand them to lists and queues.
func (t *T) uri(paths ...string) string {
	id := t.Tree("CON-01", "/identity").Str("machineIdentifier")
	for i, p := range paths {
		paths[i] = p[strings.LastIndex(p, "/")+1:]
	}
	return "server://" + id + "/com.plexapp.plugins.library/library/metadata/" + strings.Join(paths, ",")
}

func lists(t *T) {
	l := library(t)
	a, b, c := l.key(t, bunny), l.key(t, sintel), l.key(t, steel)
	key := func(p string) string { return p[strings.LastIndex(p, "/")+1:] }

	made := t.do("LIB-pl", http.MethodPost, "/playlists", 200, "type", "video", "title", "plexlab", "smart", "0", "uri", t.uri(a, b)).Items()
	t.Need("LIB-pl", len(made) == 1 && made[0].Str("ratingKey") != "", "creating a playlist returns it")
	path := "/playlists/" + made[0].Str("ratingKey")
	gone := false
	defer func() {
		if !gone {
			t.C.Do(t, http.MethodDelete, path, nil, nil)
		}
	}()
	content := func() []*tree.Node { return t.Tree("LIB-pl", path+"/items").Items() }
	order := func(want ...string) bool { return keys(content()) == strings.Join(want, ",") }
	t.do("LIB-pl", http.MethodPut, path+"/items", 200, "uri", t.uri(c))
	it := content()
	t.Need("LIB-pl", order(key(a), key(b), key(c)), "the playlist has the titles in the order they were added")
	ids := map[string]bool{}
	for _, i := range it {
		ids[i.Str("playlistItemID")] = true
	}
	t.Need("LIB-pl", len(ids) == 3 && !ids[""], "every entry has its own playlistItemID")
	t.do("LIB-pl-move", http.MethodPut, path+"/items/"+it[2].Str("playlistItemID")+"/move", 200, "after", "0")
	t.Check("LIB-pl-move", order(key(c), key(a), key(b)), "after=0 moves an entry to the top")
	t.do("LIB-pl-move", http.MethodPut, path+"/items/"+it[2].Str("playlistItemID")+"/move", 200, "after", it[0].Str("playlistItemID"))
	t.Check("LIB-pl-move", order(key(a), key(c), key(b)), "after=<entry> moves an entry behind it")
	t.do("LIB-pl", http.MethodDelete, path+"/items/"+it[2].Str("playlistItemID"), 200)
	t.Check("LIB-pl", order(key(a), key(b)), "an entry can be removed")
	head := t.Tree("LIB-pl", path).Items()
	t.Need("LIB-pl", len(head) == 1, "the playlist itself answers")
	t.Check("LIB-pl", head[0].Int("leafCount") == 2 && head[0].Int("duration") > 1000 && head[0].Str("playlistType") == "video", "the playlist has leafCount, duration and playlistType")
	smart, isBool := head[0].Attrs["smart"].(bool)
	t.Check("LIB-pl", !t.C.App.JSON || isBool && !smart, "smart is a boolean in JSON (%v)", head[0].Attrs["smart"])
	listed := false
	for _, p := range t.Tree("LIB-pl", "/playlists", "playlistType", "video").Items() {
		listed = listed || p.Str("ratingKey") == made[0].Str("ratingKey")
	}
	t.Check("LIB-pl", listed, "/playlists lists it")
	t.do("LIB-32", http.MethodDelete, path, 204)
	gone = true
	r, err := t.C.Get(t, path, nil)
	t.Check("LIB-32", err == nil && r.Status == 404, "a deleted playlist is 404")

	made = t.do("LIB-col", http.MethodPost, "/library/collections", 200, "type", "1", "title", "plexlab", "smart", "0", "sectionId", l.movies, "uri", t.uri(a)).Items()
	t.Need("LIB-col", len(made) == 1 && made[0].Str("type") == "collection", "creating a collection returns it")
	col := "/library/collections/" + made[0].Str("ratingKey")
	defer t.C.Do(t, http.MethodDelete, col, nil, nil)
	t.do("LIB-col", http.MethodPut, col+"/items", 200, "uri", t.uri(b))
	t.Check("LIB-col", len(t.Tree("LIB-col", col+"/children").Items()) == 2, "the collection has both titles")
	found := false
	for _, x := range t.Tree("LIB-col", "/library/sections/"+l.movies+"/collections").Items() {
		found = found || x.Str("ratingKey") == made[0].Str("ratingKey")
	}
	t.Check("LIB-col", found, "the library lists the collection")
	t.do("LIB-col", http.MethodDelete, col+"/items/"+key(b), 200)
	t.Check("LIB-col", keys(t.Tree("LIB-col", col+"/children").Items()) == key(a), "a title can be removed from the collection")

	rating := func() string { return t.Tree("MET-rate", a).Items()[0].Str("userRating") }
	for _, v := range []string{"7", "-1"} {
		t.do("MET-rate", http.MethodPut, "/:/rate", 200, "key", key(a), "identifier", "com.plexapp.plugins.library", "rating", v)
		want := strings.TrimPrefix(v, "-1")
		t.Check("MET-rate", strings.TrimSuffix(rating(), ".0") == want, "after rating %s userRating is %q (got %q)", v, want, rating())
	}
}

// play reports one playback of a title up to a position.
func (t *T) play(path, duration string, ms ...string) {
	s, st := t.Session(), "playing"
	for i, at := range append(ms, ms[len(ms)-1]) {
		if i == len(ms) {
			st = "stopped"
		}
		r, err := t.C.Do(t, http.MethodGet, "/:/timeline", query("ratingKey", path[strings.LastIndex(path, "/")+1:], "key", path, "state", st, "time", at, "duration", duration, "playbackTime", at, "hasMDE", "1"),
			map[string]string{"X-Plex-Session-Identifier": s})
		t.Need("SES-timeline", err == nil && r.Status == 200, "timeline %s answers 200", st)
	}
}

func next(t *T) {
	l := library(t)
	movie := l.key(t, bunny)
	mark := func(verb string, paths ...string) {
		for _, p := range paths {
			t.do("SES-scrobble", http.MethodGet, "/:/"+verb, 200, "identifier", "com.plexapp.plugins.library", "key", p[strings.LastIndex(p, "/")+1:])
		}
	}
	state := func(p string) *tree.Node { return t.Tree("SES-state", p).Items()[0] }
	row := func() (all []string) {
		for _, h := range t.Tree("HUB-cw", "/hubs/continueWatching").Children["Hub"] {
			for _, it := range h.Items() {
				all = append(all, it.Str("ratingKey"))
			}
		}
		return all
	}
	in := func(p string) (n int) {
		for _, k := range row() {
			if "/library/metadata/"+k == p {
				n++
			}
		}
		return n
	}
	mark("unscrobble", movie)
	defer mark("unscrobble", movie)

	// Watched means: one playback crosses the threshold.
	threshold := ""
	for _, s := range t.Tree("SES-22", "/:/prefs").Children["Setting"] {
		if s.Str("id") == "LibraryVideoPlayedThreshold" {
			threshold = s.Str("value")
		}
	}
	t.Check("SES-22", threshold == "90", "the preference LibraryVideoPlayedThreshold is 90 (got %q)", threshold)
	t.play(movie, "600000", "300000", "570000")
	t.Check("SES-22", state(movie).Int("viewCount") == 1, "a playback from 50 %% to 95 %% marks the film watched once (viewCount %s)", state(movie).Str("viewCount"))
	mark("unscrobble", movie)

	// A row can be cleaned without losing the position.
	t.play(movie, "600000", "150000")
	t.Need("HUB-cw", in(movie) == 1, "a started film is in Continue Watching once")
	t.do("HUB-cw-remove", http.MethodPut, "/actions/removeFromContinueWatching", 200, "ratingKey", movie[strings.LastIndex(movie, "/")+1:])
	t.Check("HUB-cw-remove", in(movie) == 0, "a removed film is gone from Continue Watching")
	t.Check("HUB-cw-remove", state(movie).Int("viewOffset") == 150000, "a removed film keeps its position")
	t.play(movie, "600000", "170000")
	t.Check("HUB-cw-remove", in(movie) == 1, "new progress brings it back")

	// Shows: the started episode, then the next one, one entry per show.
	show := "/library/metadata/" + l.show.Str("ratingKey")
	var eps []string
	for _, e := range t.Tree("LIB-13", show+"/grandchildren").Items() {
		eps = append(eps, "/library/metadata/"+e.Str("ratingKey"))
	}
	all := t.Tree("LIB-14", show+"/allLeaves").Items()
	t.Check("LIB-14", len(eps) == len(all) && len(eps) > 0, "/grandchildren and /allLeaves list the same number of episodes (%d, %d)", len(eps), len(all))
	first, second, length := "", "", ""
	for i, e := range all {
		if e.Str("parentIndex") == "1" && e.Str("index") == "1" && i+1 < len(all) {
			first, second, length = "/library/metadata/"+e.Str("ratingKey"), "/library/metadata/"+all[i+1].Str("ratingKey"), e.Str("duration")
		}
	}
	t.Need("LIB-14", first != "", "the show has S01E01 and an episode after it")
	mark("unscrobble", eps...)
	defer mark("unscrobble", eps...)
	deck := func() string {
		d := t.Tree("MET-deck", show, "includeOnDeck", "1").Items()[0].First("OnDeck")
		t.Need("MET-deck", d != nil && len(d.Items()) == 1, "the show's page has one OnDeck episode")
		t.Check("MET-deck", !t.C.App.JSON || d.Single["Metadata"], "OnDeck.Metadata is an object in JSON, not a list")
		return "/library/metadata/" + d.Items()[0].Str("ratingKey")
	}
	t.play(first, length, "20000", "70000")
	t.Check("HUB-cw", in(first) == 1, "a started episode is in Continue Watching")
	t.Check("MET-deck", deck() == first, "the show's page offers the started episode")
	mark("scrobble", first)
	t.Check("HUB-cw-next", in(first) == 0 && in(second) == 1, "after an episode Continue Watching offers the next one, once")
	t.Check("MET-deck", deck() == second, "the show's page offers the next episode")
}

func filter(t *T) {
	l := library(t)
	all := "/library/sections/" + l.movies + "/all"
	full := t.Tree("LIB-02", all).Items()
	meta := t.Tree("LIB-07", all, "includeMeta", "1", "X-Plex-Container-Start", "0", "X-Plex-Container-Size", "0")
	t.Check("LIB-07", len(meta.Items()) == 0 && meta.Int("totalSize") == len(full), "start=0 and size=0 give only the number of titles")
	m := meta.First("Meta")
	t.Need("LIB-meta", m != nil && len(m.Children["Type"]) > 0 && len(m.Children["FieldType"]) > 0, "includeMeta=1 sends types and field types")
	active := 0
	for _, ty := range m.Children["Type"] {
		if yes(ty, "active") {
			active++
			t.Check("LIB-meta", len(ty.Children["Filter"]) > 0 && len(ty.Children["Sort"]) > 0, "the active type has filters and sort orders")
		}
	}
	t.Check("LIB-meta", active == 1, "one type is active (%d)", active)
	for _, f := range m.Children["FieldType"] {
		t.Check("LIB-meta", len(f.Children["Operator"]) > 0, "field type %s has operators", f.Str("type"))
	}

	pick := func(ok func(year int) bool) string {
		var w []*tree.Node
		for _, it := range full {
			if ok(it.Int("year")) {
				w = append(w, it)
			}
		}
		return keys(w)
	}
	t.Need("LIB-02", l.byGuid[sintel] != nil, "the library has Sintel")
	year := l.byGuid[sintel].Int("year")
	y := l.byGuid[sintel].Str("year")
	for _, c := range []struct{ name, key, want string }{
		{"newer than", "year>>", pick(func(n int) bool { return n > year })},
		{"older than", "year<<", pick(func(n int) bool { return n < year })},
		{"not", "year!", pick(func(n int) bool { return n != year })},
		{"exactly", "year", pick(func(n int) bool { return n == year })},
	} {
		got := keys(t.Tree("LIB-filter", all, c.key, y).Items())
		t.Check("LIB-filter", got == c.want, "the filter %q %s %s finds the right titles (want %s, got %s)", c.key, c.name, y, c.want, got)
	}

	sum := 0
	letters := t.Tree("LIB-letter", "/library/sections/"+l.movies+"/firstCharacter").Children["Directory"]
	for _, d := range letters {
		sum += d.Int("size")
		t.Check("LIB-letter", d.Str("key") != "" && d.Str("title") != "", "a letter has key and title")
	}
	t.Check("LIB-letter", sum == len(full), "the letters add up to all titles (%d of %d)", sum, len(full))
	cats := t.Tree("LIB-tab", "/library/sections/"+l.movies+"/categories").Children["Directory"]
	t.Need("LIB-tab", len(cats) > 0, "the library has categories")
	path, raw, _ := strings.Cut(cats[0].Str("key"), "?")
	name, value, _ := strings.Cut(raw, "=")
	t.Check("LIB-tab", len(t.Tree("LIB-tab", path, name, value).Items()) > 0, "the first category opens and is not empty")
	t.Check("LIB-tab", len(t.Tree("LIB-tab", "/library/sections/"+l.movies+"/folder").Items()) == len(full), "the folder view has every film")

	res := t.Tree("HUB-search", "/library/search", "query", "sintel", "limit", "10", "searchTypes", "movies,tv").Children["SearchResult"]
	t.Need("HUB-search", len(res) > 0, "/library/search finds Sintel")
	hit := res[0].Items()
	t.Check("HUB-search", len(hit) == 1 && hit[0].Str("ratingKey") == l.byGuid[sintel].Str("ratingKey") && (!t.C.App.JSON || res[0].Single["Metadata"]), "a search result has one Metadata, an object in JSON")
	none := t.Tree("HUB-search", "/library/search", "query", "xyzzyq", "limit", "10", "searchTypes", "movies,tv")
	t.Check("HUB-search", len(none.Children["SearchResult"]) == 0, "a search without hits is empty")
}
