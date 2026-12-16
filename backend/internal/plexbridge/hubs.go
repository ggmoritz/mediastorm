package plexbridge

import (
	"cmp"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"novastream/internal/jellyfinbridge/dto"
)

// Hubs are the rows of the home page, a library's "Recommended" page and the
// search. Each has a key that lists everything behind the row, with paging.

type hub struct {
	id, context, title, kind, key, style string
	promoted                             bool
	items                                func() []dto.BaseItemDto
}

const defaultHubCount = 12

// continueWatching merges Jellyfin's two rows into Plex's one: what is
// half-watched and the next episode of every started show, one entry per
// show, the last watched first.
func (s *Server) continueWatching(r *http.Request, only *section, all []section) []dto.BaseItemDto {
	var resume, next []dto.BaseItemDto
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		resume, _ = s.list(r, "/useritems/resume", url.Values{"MediaTypes": {"Video"}, "Limit": {"100"}})
	}()
	go func() {
		defer wg.Done()
		next, _ = s.list(r, "/shows/nextup", url.Values{"Limit": {"100"}, "EnableResumable": {"false"}})
	}()
	wg.Wait()
	seen := map[string]bool{}
	var out []dto.BaseItemDto
	for _, it := range append(resume, next...) {
		id := it.SeriesID
		if id == "" {
			id = it.ID
		}
		if seen[id] || only != nil && s.sectionOf(r, all, it).num != only.num {
			continue
		}
		seen[id] = true
		out = append(out, it)
	}
	slices.SortStableFunc(out, func(a, b dto.BaseItemDto) int {
		_, x, _ := played(a)
		_, y, _ := played(b)
		return cmp.Compare(y, x)
	})
	return out
}

// added lists a section by date added; a ranking keeps its order.
func (s *Server) added(r *http.Request, sec section) func() []dto.BaseItemDto {
	return func() []dto.BaseItemDto {
		items, _ := s.sectionItems(r, sec, "")
		arrange(items, "addedAt:desc")
		return items
	}
}

func sectionHubID(sec section, name string) string {
	prefix := "movie"
	if sec.kind == "show" {
		prefix = "tv"
	}
	return prefix + "." + name + "." + text(sec.num)
}

func (s *Server) homeHubs(r *http.Request, all []section) []hub {
	hubs := []hub{{id: "home.continue", context: "hub.home.continue", title: "Continue Watching", kind: "mixed", key: "/hubs/home/continueWatching", style: "hero", promoted: true,
		items: func() []dto.BaseItemDto { return s.continueWatching(r, nil, all) }}}
	for _, sec := range all {
		kind := "1"
		if sec.kind == "show" {
			kind = "2"
		}
		hubs = append(hubs, hub{id: sectionHubID(sec, "recentlyadded"), context: "hub." + strings.SplitN(sectionHubID(sec, ""), ".", 2)[0] + ".recentlyadded", title: "Recently Added in " + sec.title, kind: sec.kind,
			key: "/hubs/home/recentlyAdded?type=" + kind + "&sectionID=" + text(sec.num), style: "shelf", promoted: true, items: s.added(r, sec)})
	}
	return hubs
}

func (s *Server) sectionHubs(r *http.Request, all []section, sec section) []hub {
	name := "movie"
	episode := sec.kind
	if sec.kind == "show" {
		name, episode = "tv", "episode"
	}
	listed := func(sort string, f url.Values) func() []dto.BaseItemDto {
		return func() []dto.BaseItemDto {
			items, _ := s.sectionItems(r, sec, "")
			items = s.filter(items, f)
			arrange(items, sort)
			return items
		}
	}
	return []hub{
		{id: name + ".inprogress." + text(sec.num), context: "hub." + name + ".inprogress", title: "Continue Watching", kind: episode, key: "/hubs/sections/" + text(sec.num) + "/continueWatching/items", style: "shelf",
			items: func() []dto.BaseItemDto { return s.continueWatching(r, &sec, all) }},
		{id: name + ".recentlyadded." + text(sec.num), context: "hub." + name + ".recentlyadded", title: "Recently Added", kind: sec.kind, key: sec.path() + "/all?sort=addedAt:desc", style: "shelf", items: s.added(r, sec)},
		{id: name + ".recentlyreleased." + text(sec.num), context: "hub." + name + ".recentlyreleased", title: "Recently Released", kind: sec.kind, key: sec.path() + "/all?sort=originallyAvailableAt:desc", style: "shelf", items: listed("originallyAvailableAt:desc", nil)},
		{id: name + ".topunwatched." + text(sec.num), context: "hub." + name + ".topunwatched", title: "Top Unplayed", kind: sec.kind, key: sec.path() + "/all?sort=audienceRating:desc&unwatched=1", style: "shelf", items: listed("audienceRating:desc", url.Values{"unwatched": {"1"}})},
	}
}

func (s *Server) hubNode(r *http.Request, h hub, all []section, count int) *node {
	items := h.items()
	n := el("Hub")
	if len(items) > 0 {
		keys := make([]string, 0, count)
		for _, it := range cut(items, 0, count) {
			keys = append(keys, text(s.ids.num(it.ID)))
		}
		n.set("hubKey", "/library/metadata/"+strings.Join(keys, ","))
	}
	shown := cut(items, 0, count)
	n.set("key", h.key).set("title", h.title).set("type", h.kind).set("hubIdentifier", h.id).set("context", h.context).
		set("size", len(shown)).set("more", len(items) > len(shown)).set("style", h.style).opt("promoted", h.promoted)
	for _, it := range shown {
		n.add(s.metadata(it, view{section: s.sectionOf(r, all, it), req: r}))
	}
	return n
}

func (s *Server) sendHubs(w http.ResponseWriter, r *http.Request, hubs []hub, all []section, c *node) {
	count := intParam(r, "count", defaultHubCount)
	if count <= 0 {
		count = defaultHubCount
	}
	made := make([]*node, len(hubs))
	var wg sync.WaitGroup
	for i, h := range hubs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			made[i] = s.hubNode(r, h, all, count)
		}()
	}
	wg.Wait()
	for _, n := range made {
		if len(n.kids) > 0 || param(r, "includeEmpty") == "1" {
			c.add(n)
		}
	}
	reply(w, r, c)
}

func (s *Server) handleHubs(w http.ResponseWriter, r *http.Request) {
	all := s.sections(r)
	hubs := s.homeHubs(r, all)
	if param(r, "identifier") != "" || param(r, "contentDirectoryID") != "" {
		ids := strings.Split(param(r, "identifier"), ",")
		dirs := strings.Split(param(r, "contentDirectoryID"), ",")
		hubs = slices.DeleteFunc(hubs, func(h hub) bool {
			if ids[0] != "" && !slices.Contains(ids, h.id) {
				return true
			}
			if dirs[0] == "" || h.id == "home.continue" {
				return false
			}
			return !slices.ContainsFunc(dirs, func(d string) bool { return strings.HasSuffix(h.id, "."+d) })
		})
	}
	s.sendHubs(w, r, hubs, all, container().set("allowSync", false).set("identifier", libraryID))
}

func (s *Server) handleSectionHubs(w http.ResponseWriter, r *http.Request) {
	sec, ok := s.findSection(w, r)
	if !ok {
		return
	}
	all := s.sections(r)
	c := container().set("allowSync", false).set("identifier", libraryID).set("librarySectionID", sec.num).set("librarySectionTitle", sec.title).set("librarySectionUUID", sec.uuid())
	s.sendHubs(w, r, s.sectionHubs(r, all, sec), all, c)
}

func (s *Server) sectionHub(w http.ResponseWriter, r *http.Request, sec section, _ string) {
	s.page(w, r, s.sectionHead(sec, "Continue Watching"), s.continueWatching(r, &sec, s.sections(r)), func(dto.BaseItemDto) view { return view{section: sec} })
}

// handleContinue lists everything behind "Continue Watching". Apps use it both
// as a list and, at /hubs/continueWatching, as a row.
func (s *Server) handleContinue(w http.ResponseWriter, r *http.Request) {
	all := s.sections(r)
	c := container().set("allowSync", false).set("identifier", libraryID)
	if r.URL.Path == "/hubs/continueWatching" {
		s.sendHubs(w, r, s.homeHubs(r, all)[:1], all, c)
		return
	}
	if pathVar(r, "section") != "" {
		if sec, ok := s.findSection(w, r); ok {
			s.sectionHub(w, r, sec, "")
		}
		return
	}
	s.page(w, r, c, s.continueWatching(r, nil, all), func(it dto.BaseItemDto) view { return view{section: s.sectionOf(r, all, it)} })
}

func (s *Server) handleRecentlyAdded(w http.ResponseWriter, r *http.Request) {
	all := s.sections(r)
	want := param(r, "sectionID")
	if want == "" {
		want = param(r, "librarySectionID")
	}
	var items []dto.BaseItemDto
	homes := map[string]section{}
	for _, sec := range all {
		if want != "" && want != text(sec.num) {
			continue
		}
		for _, it := range s.added(r, sec)() {
			if _, ok := homes[it.ID]; !ok {
				homes[it.ID] = sec
				items = append(items, it)
			}
		}
	}
	arrange(items, "addedAt:desc")
	s.page(w, r, container().set("allowSync", false).set("identifier", libraryID), items, func(it dto.BaseItemDto) view { return view{section: homes[it.ID]} })
}

// similarHub is the "Related" row of a detail page.
func (s *Server) similarHub(r *http.Request, it dto.BaseItemDto, all []section, count int) *node {
	if it.Type != dto.KindMovie && it.Type != dto.KindSeries {
		return nil
	}
	items, err := s.list(r, "/items/"+it.ID+"/similar", url.Values{"Limit": {strconv.Itoa(count)}})
	if err != nil || len(items) == 0 {
		return nil
	}
	kind, name := "movie", "movie"
	if it.Type == dto.KindSeries {
		kind, name = "show", "tv"
	}
	return s.hubNode(r, hub{id: name + ".similar", context: "hub." + name + ".similar", title: "Related", kind: kind, key: s.itemKey(it.ID) + "/similar", style: "shelf",
		items: func() []dto.BaseItemDto { return items }}, all, count)
}

func (s *Server) handleRelated(w http.ResponseWriter, r *http.Request) {
	guid, ok := s.guid(pathVar(r, "id"))
	if !ok {
		fail(w, http.StatusNotFound)
		return
	}
	it, err := s.item(r, guid)
	if err != nil {
		failWith(w, err)
		return
	}
	all := s.sections(r)
	c := container().set("allowSync", false).set("identifier", libraryID)
	if strings.HasSuffix(r.URL.Path, "/postplay") && it.Type != dto.KindMovie {
		// What the phone app shows after the end: like the real server,
		// related films after a film and nothing after anything else.
		reply(w, r, c)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/similar") {
		items, _ := s.list(r, "/items/"+guid+"/similar", nil)
		s.page(w, r, c, items, func(it dto.BaseItemDto) view { return view{section: s.sectionOf(r, all, it)} })
		return
	}
	if hub := s.similarHub(r, it, all, intParam(r, "count", defaultHubCount)); hub != nil {
		c.add(hub)
	}
	reply(w, r, c)
}

// --- search --------------------------------------------------------------------

// find searches the catalogue and the names of the libraries' own titles.
func (s *Server) find(r *http.Request, query string, all []section) []dto.BaseItemDto {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	var out []dto.BaseItemDto
	seen := map[string]bool{}
	add := func(items []dto.BaseItemDto) {
		for _, it := range items {
			if !seen[it.ID] {
				seen[it.ID] = true
				out = append(out, it)
			}
		}
	}
	for _, sec := range all {
		if home, ok := s.home(r, sec.guid); !ok || home.View != "" {
			continue
		}
		items, _ := s.sectionItems(r, sec, "")
		add(slices.DeleteFunc(items, func(it dto.BaseItemDto) bool { return !matchesWords(it.Name, query) }))
	}
	items, _ := s.list(r, "/items", url.Values{"SearchTerm": {query}, "IncludeItemTypes": {"Movie,Series,Episode"}, "Recursive": {"true"}, "Limit": {"100"}})
	add(items)
	return out
}

// matchesWords: every word of the query begins a word of the name.
func matchesWords(name, query string) bool {
	words := strings.Fields(strings.ToLower(name))
	for _, q := range strings.Fields(strings.ToLower(query)) {
		if !slices.ContainsFunc(words, func(w string) bool { return strings.HasPrefix(w, q) }) {
			return false
		}
	}
	return true
}

var searchGroups = []struct{ id, title, kind string }{
	{"movie", "Movies", dto.KindMovie}, {"show", "Shows", dto.KindSeries}, {"episode", "Episodes", dto.KindEpisode},
}

func (s *Server) handleHubSearch(w http.ResponseWriter, r *http.Request) {
	all := s.sections(r)
	found := s.find(r, param(r, "query"), all)
	limit := intParam(r, "limit", 3)
	only := param(r, "sectionId")
	c := container().set("allowSync", false).set("identifier", libraryID)
	for _, g := range searchGroups {
		n := el("Hub")
		var items []dto.BaseItemDto
		for _, it := range found {
			if it.Type == g.kind && (only == "" || text(s.sectionOf(r, all, it).num) == only) {
				items = append(items, it)
			}
		}
		shown := cut(items, 0, limit)
		n.set("title", g.title).set("type", g.id).set("hubIdentifier", g.id).set("context", "").set("size", len(shown)).set("more", len(items) > len(shown)).set("style", "shelf")
		for _, it := range shown {
			n.add(s.metadata(it, view{section: s.sectionOf(r, all, it), req: r}).set("score", "0.9"))
		}
		c.add(n)
	}
	reply(w, r, c)
}

// handleLibrarySearch is the newer search: one typed object per result.
func (s *Server) handleLibrarySearch(w http.ResponseWriter, r *http.Request) {
	all := s.sections(r)
	kinds := param(r, "searchTypes")
	c := container().set("allowSync", false).set("identifier", libraryID)
	for i, it := range cut(s.find(r, param(r, "query"), all), 0, intParam(r, "limit", 30)) {
		if it.Type == dto.KindEpisode && kinds != "" && !strings.Contains(kinds, "episode") && !strings.Contains(kinds, "tv") {
			continue
		}
		m := s.metadata(it, view{section: s.sectionOf(r, all, it), req: r})
		m.single = true
		c.add(el("SearchResult").set("score", float64(1000-min(i, 900))/1000).add(m))
	}
	reply(w, r, c)
}
