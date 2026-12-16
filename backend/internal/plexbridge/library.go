package plexbridge

import (
	"log"

	"net/http"
	"net/url"

	"slices"
	"strconv"
	"strings"

	"github.com/gorilla/mux"

	"novastream/internal/jellyfinbridge"
	"novastream/internal/jellyfinbridge/dto"
)

// Library sections, their lists and filters. The core hands over a section's
// whole list; sorting, filtering and paging follow Plex's rules here.

func pathVar(r *http.Request, name string) string {
	v := mux.Vars(r)[name]
	if u, err := url.PathUnescape(v); err == nil {
		return u
	}
	return v
}

// section is a library: one of the core's film or show views.
type section struct {
	num   int64
	guid  string
	title string
	kind  string // movie or show
	agent string
	video bool // recordings: videos without a catalogue entry
}

func (sec section) path() string { return "/library/sections/" + text(sec.num) }

// uuid formats the core's id the way Plex writes section ids.
func (sec section) uuid() string {
	g := sec.guid
	if len(g) != 32 {
		return g
	}
	return g[:8] + "-" + g[8:12] + "-" + g[12:16] + "-" + g[16:20] + "-" + g[20:]
}

// views lists the core's libraries of a profile.
func (s *Server) views(r *http.Request) []dto.BaseItemDto {
	items, err := s.list(r, "/userviews", nil)
	if err != nil {
		log.Printf("[plex-bridge] libraries: %v", err)
	}
	return items
}

func (s *Server) sections(r *http.Request) []section {
	var out []section
	for _, v := range s.views(r) {
		sec := section{num: s.ids.num(v.ID), guid: v.ID, title: v.Name}
		switch v.CollectionType {
		case dto.CollectionMovies:
			sec.kind, sec.agent = "movie", "tv.plex.agents.movie"
		case dto.CollectionTVShows:
			sec.kind, sec.agent = "show", "tv.plex.agents.series"
		case dto.CollectionHomeVideos:
			sec.kind, sec.agent, sec.video = "movie", "tv.plex.agents.none", true
		default:
			continue
		}
		out = append(out, sec)
	}
	return out
}

// home asks the core where an item lives.
func (s *Server) home(r *http.Request, guid string) (jellyfinbridge.ItemHome, bool) {
	if c, ok := s.deps.Core.(interface {
		ItemHome(profileID, id string) (jellyfinbridge.ItemHome, bool)
	}); ok {
		return c.ItemHome(who(r).Profile.ID, guid)
	}
	return jellyfinbridge.ItemHome{}, false
}

// sectionOf picks the one library Plex wants for an item: where it lives, or
// the first of its type for titles any library may list.
func (s *Server) sectionOf(r *http.Request, all []section, it dto.BaseItemDto) section {
	if home, ok := s.home(r, it.ID); ok && home.View != "" {
		for _, sec := range all {
			if sec.guid == home.View {
				return sec
			}
		}
	}
	kind := "movie"
	if it.Type == dto.KindSeries || it.Type == dto.KindSeason || it.Type == dto.KindEpisode {
		kind = "show"
	}
	for _, sec := range all {
		if sec.kind == kind && !sec.video {
			return sec
		}
	}
	return section{}
}

func (s *Server) findSection(w http.ResponseWriter, r *http.Request) (section, bool) {
	for _, sec := range s.sections(r) {
		if text(sec.num) == pathVar(r, "section") {
			return sec, true
		}
	}
	fail(w, http.StatusNotFound)
	return section{}, false
}

func (s *Server) sectionNode(sec section) *node {
	scanner := "Plex Movie"
	if sec.kind == "show" {
		scanner = "Plex TV Series"
	}
	if sec.video {
		scanner = "Plex Video Files"
	}
	at := s.started.Unix()
	return el("Directory").set("allowSync", false).set("art", "/:/resources/"+sec.kind+"-fanart.jpg").set("composite", sec.path()+"/composite/1").
		set("filters", true).set("refreshing", false).set("thumb", "/:/resources/"+sec.kind+".png").
		set("key", text(sec.num)).set("type", sec.kind).set("title", sec.title).set("agent", sec.agent).set("scanner", scanner).
		set("language", "en-US").set("uuid", sec.uuid()).set("updatedAt", at).set("createdAt", at).set("scannedAt", at).
		set("content", true).set("directory", true).set("contentChangedAt", at).set("hidden", 0).
		add(el("Location").set("id", sec.num).set("path", "/mediastorm/"+strings.ReplaceAll(strings.ToLower(sec.title), " ", "-")))
}

func (s *Server) handleSections(w http.ResponseWriter, r *http.Request) {
	c := container().set("allowSync", false).set("title1", "Plex Library")
	for _, sec := range s.sections(r) {
		c.add(s.sectionNode(sec))
	}
	reply(w, r, c)
}

func (s *Server) sectionHead(sec section, title2 string) *node {
	return container().set("allowSync", false).set("art", "/:/resources/"+sec.kind+"-fanart.jpg").set("identifier", libraryID).
		set("librarySectionID", sec.num).set("librarySectionTitle", sec.title).set("librarySectionUUID", sec.uuid()).
		set("thumb", "/:/resources/"+sec.kind+".png").set("title1", sec.title).set("title2", title2)
}

// handleSection is the old directory of a section; newer apps only test that
// it answers.
func (s *Server) handleSection(w http.ResponseWriter, r *http.Request) {
	sec, ok := s.findSection(w, r)
	if !ok {
		return
	}
	c := container().set("allowSync", false).set("art", "/:/resources/"+sec.kind+"-fanart.jpg").set("content", "secondary").set("identifier", libraryID).
		set("librarySectionID", sec.num).set("thumb", "/:/resources/"+sec.kind+".png").set("title1", sec.title).set("viewGroup", "secondary")
	for _, d := range [][2]string{{"all", "All"}, {"unwatched", "Unwatched"}, {"newest", "Recently Released"}, {"recentlyAdded", "Recently Added"}, {"onDeck", "On Deck"}, {"genre", "By Genre"}, {"year", "By Year"}, {"firstCharacter", "By First Letter"}} {
		dir := el("Directory").set("key", d[0]).set("title", d[1])
		if d[0] == "genre" || d[0] == "year" || d[0] == "firstCharacter" {
			dir.set("secondary", true)
		}
		c.add(dir)
	}
	reply(w, r, c)
}

var plexType = map[string]string{"1": dto.KindMovie, "2": dto.KindSeries, "3": dto.KindSeason, "4": dto.KindEpisode}

// sectionItems lists a section, or the episodes or seasons of its shows.
func (s *Server) sectionItems(r *http.Request, sec section, kind string) ([]dto.BaseItemDto, error) {
	q := url.Values{"ParentId": {sec.guid}}
	switch {
	case sec.kind == "show" && kind == "4":
		q.Set("Recursive", "true")
		q.Set("IncludeItemTypes", dto.KindEpisode)
	case kind != "" && (sec.kind == "movie") != (kind == "1"), kind == "3":
		return nil, nil
	}
	items, err := s.list(r, "/items", q)
	if kind == "4" {
		items = slices.DeleteFunc(items, func(it dto.BaseItemDto) bool { return it.Type != dto.KindEpisode })
	}
	return items, err
}

func (s *Server) handleAll(w http.ResponseWriter, r *http.Request) {
	sec, ok := s.findSection(w, r)
	if !ok {
		return
	}
	kind := param(r, "type")
	if kind != "" && plexType[kind] == "" {
		reply(w, r, s.pageInfo(w, r, s.sectionHead(sec, "All"), 0, 0))
		return
	}
	items, err := s.sectionItems(r, sec, kind)
	if err != nil {
		failWith(w, err)
		return
	}
	q := r.URL.Query()
	switch pathVar(r, "list") {
	case "unwatched":
		q.Set("unwatched", "1")
	case "newest":
		q.Set("sort", "originallyAvailableAt:desc")
	case "recentlyAdded":
		q.Set("sort", "addedAt:desc")
	}
	items = s.filter(items, q)
	order := q.Get("sort")
	if order == "" {
		order = "titleSort"
	}
	arrange(items, order)
	title := "All Movies"
	if sec.kind == "show" {
		title = "All Shows"
	}
	c := s.sectionHead(sec, title).set("viewGroup", sec.kind)
	s.page(w, r, c, items, func(it dto.BaseItemDto) view { return view{section: sec} })
}

// page fills a container with the requested part of a list.
func (s *Server) page(w http.ResponseWriter, r *http.Request, c *node, items []dto.BaseItemDto, of func(dto.BaseItemDto) view) {
	start, size := paging(r)
	for _, it := range cut(items, start, size) {
		v := of(it)
		v.req = r
		c.add(s.metadata(it, v))
	}
	s.pageInfo(w, r, c, len(items), start)
	reply(w, r, c)
}

// paging reads the wanted range; size is -1 for everything. A size of 0 means
// "only the total" together with a start, and nothing without one.
func paging(r *http.Request) (start, size int) {
	from, count := param(r, "X-Plex-Container-Start"), param(r, "X-Plex-Container-Size")
	start, _ = strconv.Atoi(from)
	size, err := strconv.Atoi(count)
	if err != nil || size < 0 || size == 0 && from == "" {
		size = -1
	}
	return max(start, 0), size
}

func cut[T any](items []T, start, size int) []T {
	if start >= len(items) {
		return nil
	}
	items = items[start:]
	if size >= 0 && size < len(items) {
		items = items[:size]
	}
	return items
}

// pageInfo reports the total when a range was asked for.
func (s *Server) pageInfo(w http.ResponseWriter, r *http.Request, c *node, total, start int) *node {
	if param(r, "X-Plex-Container-Start") != "" || param(r, "X-Plex-Container-Size") != "" {
		c.set("totalSize", total).set("offset", start)
		w.Header().Set("X-Plex-Container-Start", strconv.Itoa(start))
		w.Header().Set("X-Plex-Container-Total-Size", strconv.Itoa(total))
	}
	return c
}

// --- sorting -------------------------------------------------------------------

// --- filters -------------------------------------------------------------------
