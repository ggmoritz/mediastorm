package plexbridge

import (
	"cmp"
	"log"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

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
	q := r.URL.Query()
	switch pathVar(r, "list") {
	case "unwatched":
		q.Set("unwatched", "1")
	case "newest":
		q.Set("sort", "originallyAvailableAt:desc")
	case "recentlyAdded":
		q.Set("sort", "addedAt:desc")
	}
	items, err := s.listed(r, sec, q)
	if err != nil {
		failWith(w, err)
		return
	}
	order := cmp.Or(q.Get("sort"), "titleSort")
	title := "All Movies"
	if sec.kind == "show" {
		title = "All Shows"
	}
	c := s.sectionHead(sec, title).set("viewGroup", sec.kind)
	if flag(r, "includeMeta") {
		c.add(s.describe(sec, kind, order))
	}
	s.page(w, r, c, items, func(it dto.BaseItemDto) view { return view{section: sec} })
}

// listed is a section's list with a query's filters and order.
func (s *Server) listed(r *http.Request, sec section, q url.Values) ([]dto.BaseItemDto, error) {
	kind := q.Get("type")
	items, err := s.sectionItems(r, sec, kind)
	if err != nil {
		return nil, err
	}
	if sec.kind == "show" && (kind == "" || kind == "2") && asksForViews(q) {
		items = s.withEpisodeViews(r, sec, items)
	}
	items = s.filter(items, q)
	arrange(items, cmp.Or(q.Get("sort"), "titleSort"))
	return items, nil
}

// asksForViews: a query filters or sorts by what was watched when.
func asksForViews(q url.Values) bool {
	for name, v := range q {
		key := strings.TrimRight(name, "!<>=")
		if name == "sort" && strings.Contains(strings.Join(v, ","), "lastViewedAt") || slices.Contains([]string{"lastViewedAt", "viewCount", "viewedOrInProgressLeafCount"}, key) {
			return true
		}
	}
	return false
}

// withEpisodeViews adds to shows what their episodes tell: when one was last
// played and whether one is begun. The core's shows only count what is left.
func (s *Server) withEpisodeViews(r *http.Request, sec section, shows []dto.BaseItemDto) []dto.BaseItemDto {
	eps, _ := s.sectionItems(r, sec, "4")
	type views struct {
		at    int64
		begun bool
	}
	of := map[string]views{}
	for _, ep := range eps {
		_, at, offset := played(ep)
		v := of[ep.SeriesID]
		v.at, v.begun = max(v.at, at), v.begun || offset > 0
		of[ep.SeriesID] = v
	}
	out := slices.Clone(shows)
	for i, it := range out {
		v, ok := of[it.ID]
		if !ok {
			continue
		}
		var u dto.UserItemData
		if it.UserData != nil {
			u = *it.UserData
		}
		if v.at > when(u.LastPlayedDate) {
			t := time.Unix(v.at, 0)
			u.LastPlayedDate = &t
		}
		if v.begun && u.PlaybackPositionTicks == 0 {
			u.PlaybackPositionTicks = 1 // a show's own position is never shown
		}
		out[i].UserData = &u
	}
	return out
}

// operators are the comparisons each type of field has.
var operators = []struct {
	kind string
	ops  [][2]string
}{
	{"tag", [][2]string{{"=", "is"}, {"!=", "is not"}}},
	{"integer", [][2]string{{"=", "is"}, {"!=", "is not"}, {">>=", "is greater than"}, {"<<=", "is less than"}}},
	{"string", [][2]string{{"=", "contains"}, {"!=", "does not contain"}, {"==", "is"}, {"!==", "is not"}, {"<=", "begins with"}, {">=", "ends with"}}},
	{"boolean", [][2]string{{"=", "is true"}, {"!=", "is false"}}},
	{"date", [][2]string{{"<<=", "is before"}, {">>=", "is after"}}},
}

// describe tells an app how the list can be filtered and sorted.
func (s *Server) describe(sec section, kind, order string) *node {
	types := []struct{ number, name, title string }{{"1", "movie", "Movies"}}
	if sec.kind == "show" {
		types = []struct{ number, name, title string }{{"2", "show", "TV Shows"}, {"3", "season", "Seasons"}, {"4", "episode", "Episodes"}}
	}
	active := slices.IndexFunc(types, func(t struct{ number, name, title string }) bool { return t.number == kind })
	meta := el("Meta").one()
	for i, t := range types {
		n := el("Type").set("key", sec.path()+"/all?type="+t.number).set("type", t.name).set("title", t.title).set("active", i == max(active, 0))
		n.add(s.filterNodes(sec)...)
		by, desc := strings.CutSuffix(order, ":desc")
		for _, so := range sortNodes(sec) {
			so.xml, so.json = "Sort", "Sort"
			if i == max(active, 0) && so.str("key") == strings.TrimSuffix(by, ":asc") {
				dir := "asc"
				if desc {
					dir = "desc"
				}
				so.set("active", true).set("activeDirection", dir)
			}
			n.add(so)
		}
		for _, f := range fields {
			if f.key == "firstCharacter" || f.key == "unwatchedLeaves" && sec.kind == "movie" || f.key == "unwatched" && sec.kind == "show" {
				continue
			}
			ft := f.kind
			if f.listed && ft == "string" {
				ft = "tag"
			}
			n.add(el("Field").set("key", f.key).set("title", f.title).set("type", ft))
		}
		meta.add(n)
	}
	meta.add(el("Type").set("key", sec.path()+"/folder").set("type", "folder").set("title", "Folders").set("active", false))
	for _, o := range operators {
		n := el("FieldType").set("type", o.kind)
		for _, op := range o.ops {
			n.add(el("Operator").set("key", op[0]).set("title", op[1]))
		}
		meta.add(n)
	}
	return meta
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

type ordering struct {
	key, title, dir string
	by              func(a, b dto.BaseItemDto) int
}

var article = regexp.MustCompile(`^(?i)(the|a|an|der|die|das) `)

func sortTitle(it dto.BaseItemDto) string {
	name := it.SortName
	if name == "" {
		name = it.Name
	}
	return strings.ToLower(article.ReplaceAllString(name, ""))
}

func number(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

func when(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.Unix()
}

func played(it dto.BaseItemDto) (count int, at int64, offset int64) {
	if it.UserData == nil {
		return 0, 0, 0
	}
	count = it.UserData.PlayCount
	if it.UserData.Played {
		count = max(count, 1)
	}
	return count, when(it.UserData.LastPlayedDate), it.UserData.PlaybackPositionTicks
}

var orderings = []ordering{
	{"titleSort", "Title", "asc", func(a, b dto.BaseItemDto) int {
		return cmp.Or(cmp.Compare(sortTitle(a), sortTitle(b)), cmp.Compare(deref(a.ParentIndexNumber), deref(b.ParentIndexNumber)), cmp.Compare(deref(a.IndexNumber), deref(b.IndexNumber)))
	}},
	{"year", "Year", "desc", func(a, b dto.BaseItemDto) int {
		return cmp.Compare(deref(a.ProductionYear), deref(b.ProductionYear))
	}},
	{"originallyAvailableAt", "Release Date", "desc", func(a, b dto.BaseItemDto) int { // episodes without dates by number
		return cmp.Or(cmp.Compare(when(a.PremiereDate), when(b.PremiereDate)), cmp.Compare(deref(a.ProductionYear), deref(b.ProductionYear)),
			cmp.Compare(deref(a.ParentIndexNumber), deref(b.ParentIndexNumber)), cmp.Compare(deref(a.IndexNumber), deref(b.IndexNumber)))
	}},
	{"rating", "Critic Rating", "desc", func(a, b dto.BaseItemDto) int { return cmp.Compare(number(a.CriticRating), number(b.CriticRating)) }},
	{"audienceRating", "Audience Rating", "desc", func(a, b dto.BaseItemDto) int {
		return cmp.Compare(number(a.CommunityRating), number(b.CommunityRating))
	}},
	{"contentRating", "Content Rating", "desc", func(a, b dto.BaseItemDto) int { return cmp.Compare(a.OfficialRating, b.OfficialRating) }},
	{"duration", "Duration", "desc", func(a, b dto.BaseItemDto) int { return cmp.Compare(millis(a.RunTimeTicks), millis(b.RunTimeTicks)) }},
	{"viewOffset", "Progress", "desc", func(a, b dto.BaseItemDto) int {
		_, _, x := played(a)
		_, _, y := played(b)
		return cmp.Compare(x, y)
	}},
	{"viewCount", "Plays", "desc", func(a, b dto.BaseItemDto) int {
		x, _, _ := played(a)
		y, _, _ := played(b)
		return cmp.Compare(x, y)
	}},
	{"addedAt", "Date Added", "desc", func(a, b dto.BaseItemDto) int { return cmp.Compare(when(a.DateCreated), when(b.DateCreated)) }},
	{"lastViewedAt", "Date Viewed", "desc", func(a, b dto.BaseItemDto) int {
		_, x, _ := played(a)
		_, y, _ := played(b)
		return cmp.Compare(x, y)
	}},
	{"random", "Randomly", "desc", nil},
}

// arrange sorts by a Plex sort expression ("year:desc,titleSort"). "core"
// keeps the core's own order (rankings).
func arrange(items []dto.BaseItemDto, expr string) {
	if expr == "core" {
		return
	}
	terms := strings.Split(expr, ",")
	for i := len(terms) - 1; i >= 0; i-- { // stable: the first term last
		name, dir, _ := strings.Cut(strings.TrimSpace(terms[i]), ":")
		if j := strings.LastIndexByte(name, '.'); j >= 0 {
			name = name[j+1:] // episode.addedAt
		}
		for _, o := range orderings {
			if o.key != name {
				continue
			}
			if o.by == nil {
				rand.Shuffle(len(items), func(a, b int) { items[a], items[b] = items[b], items[a] })
				break
			}
			if strings.HasPrefix(dir, "desc") {
				sortBy(items, func(a, b dto.BaseItemDto) int { return o.by(b, a) })
			} else {
				sortBy(items, o.by)
			}
			break
		}
	}
}

// --- filters -------------------------------------------------------------------

// field is something lists can be filtered by: the values an item has.
type field struct {
	key, title, kind string
	listed           bool // offered as a list of values
	values           func(dto.BaseItemDto) []string
}

func one(v string) []string {
	if v == "" {
		return nil
	}
	return []string{v}
}

func people(it dto.BaseItemDto, kinds ...string) []string {
	var out []string
	for _, p := range it.People {
		if slices.Contains(kinds, p.Type) {
			out = append(out, p.Name)
		}
	}
	return out
}

func yesNo(b bool) []string {
	if b {
		return []string{"1"}
	}
	return []string{"0"}
}

func unwatched(it dto.BaseItemDto) bool {
	if it.UserData == nil {
		return true
	}
	if it.UserData.UnplayedItemCount != nil {
		return *it.UserData.UnplayedItemCount > 0
	}
	return !it.UserData.Played
}

var fields = []field{
	{"genre", "Genre", "string", true, func(it dto.BaseItemDto) []string { return it.Genres }},
	{"year", "Year", "integer", true, func(it dto.BaseItemDto) []string {
		if deref(it.ProductionYear) == 0 {
			return nil
		}
		return []string{strconv.Itoa(*it.ProductionYear)}
	}},
	{"decade", "Decade", "integer", true, func(it dto.BaseItemDto) []string {
		if deref(it.ProductionYear) == 0 {
			return nil
		}
		return []string{strconv.Itoa(*it.ProductionYear / 10 * 10)}
	}},
	{"contentRating", "Content Rating", "string", true, func(it dto.BaseItemDto) []string { return one(it.OfficialRating) }},
	{"studio", "Studio", "string", true, func(it dto.BaseItemDto) []string {
		var out []string
		for _, st := range it.Studios {
			out = append(out, st.Name)
		}
		return out
	}},
	{"director", "Director", "string", true, func(it dto.BaseItemDto) []string { return people(it, "Director") }},
	{"actor", "Actor", "string", true, func(it dto.BaseItemDto) []string { return people(it, "Actor", "GuestStar") }},
	{"country", "Country", "string", true, func(it dto.BaseItemDto) []string { return it.ProductionLocations }},
	{"unwatched", "Unplayed", "boolean", false, func(it dto.BaseItemDto) []string { return yesNo(unwatched(it)) }},
	{"unwatchedLeaves", "Unplayed", "boolean", false, func(it dto.BaseItemDto) []string { return yesNo(unwatched(it)) }},
	{"inProgress", "In Progress", "boolean", false, func(it dto.BaseItemDto) []string {
		_, _, offset := played(it)
		return yesNo(offset > 0)
	}},
	{"title", "Title", "string", false, func(it dto.BaseItemDto) []string { return []string{it.Name} }},
	{"firstCharacter", "First Letter", "string", false, func(it dto.BaseItemDto) []string { return []string{firstLetter(it)} }},
	{"viewCount", "Plays", "integer", false, func(it dto.BaseItemDto) []string {
		n, _, _ := played(it)
		if it.Type == dto.KindSeries {
			n = max(n, leavesSeen(it, false))
		}
		return []string{strconv.Itoa(n)}
	}},
	{"audienceRating", "Audience Rating", "integer", false, func(it dto.BaseItemDto) []string {
		return one(strconv.FormatFloat(number(it.CommunityRating), 'f', -1, 64))
	}},
	{"duration", "Duration", "integer", false, func(it dto.BaseItemDto) []string { return []string{text(millis(it.RunTimeTicks))} }},
	{"addedAt", "Date Added", "date", false, func(it dto.BaseItemDto) []string { return []string{text(when(it.DateCreated))} }},
	{"lastViewedAt", "Last Played", "date", false, func(it dto.BaseItemDto) []string {
		_, at, _ := played(it)
		return []string{text(at)}
	}},
	{"originallyAvailableAt", "Release Date", "date", false, func(it dto.BaseItemDto) []string { return []string{text(when(it.PremiereDate))} }},
}

// queryFields filter lists like fields, but apps do not offer them: the real
// server's rows use them.
var queryFields = []field{
	{"viewOffset", "Progress", "integer", false, func(it dto.BaseItemDto) []string {
		_, _, offset := played(it)
		return []string{text(offset / 10000)}
	}},
	{"viewedOrInProgressLeafCount", "Played or Begun", "integer", false, func(it dto.BaseItemDto) []string {
		return []string{strconv.Itoa(leavesSeen(it, true))}
	}},
}

// leavesSeen counts the episodes of a show that were played, with begunToo
// also a show of which an episode is only begun; anything else counts 1 if
// it was played (or begun).
func leavesSeen(it dto.BaseItemDto, begunToo bool) int {
	count, at, offset := played(it)
	if it.Type != dto.KindSeries && it.Type != dto.KindSeason {
		if count > 0 || begunToo && offset > 0 {
			return 1
		}
		return 0
	}
	total := deref(it.RecursiveItemCount)
	if total == 0 {
		total = deref(it.EpisodeCount)
	}
	seen := 0
	if u := it.UserData; u != nil && u.UnplayedItemCount != nil {
		seen = max(total-*u.UnplayedItemCount, 0)
	} else if u != nil && u.Played {
		seen = total
	}
	if seen == 0 && begunToo && (at > 0 || offset > 0) {
		seen = 1
	}
	return seen
}

func findField(key string) (field, bool) {
	for _, f := range append(fields[:len(fields):len(fields)], queryFields...) {
		if f.key == key {
			return f, true
		}
	}
	return field{}, false
}

func firstLetter(it dto.BaseItemDto) string {
	for _, c := range strings.ToUpper(sortTitle(it)) {
		if c >= 'A' && c <= 'Z' {
			return string(c)
		}
		return "#"
	}
	return "#"
}

// condition is one filter of a query: genre=12,15 or year>>=2010.
type condition struct {
	field
	op     string
	values []string
}

// conditions reads the filters of a query. The operator is the tail of the
// parameter name: "year>>=2010" arrives as name "year>>" and value "2010".
func (s *Server) conditions(q url.Values) []condition {
	var out []condition
	for name, given := range q {
		key := strings.TrimRight(name, "!<>=")
		op := name[len(key):]
		if i := strings.LastIndexByte(key, '.'); i >= 0 {
			key = key[i+1:]
		}
		f, ok := findField(key)
		if !ok {
			continue
		}
		for _, v := range given {
			c := condition{field: f, op: op}
			for _, part := range strings.Split(v, ",") {
				if f.listed && f.kind == "string" { // a value's number stands for its name
					if n, err := strconv.ParseInt(part, 10, 64); err == nil {
						if k, ok := s.ids.key(n); ok {
							if name, ok := strings.CutPrefix(k, f.key+":"); ok {
								part = name
							}
						}
					}
				}
				if f.kind == "date" {
					part = dateValue(part)
				}
				c.values = append(c.values, strings.ToLower(part))
			}
			out = append(out, c)
		}
	}
	return out
}

// dateValue turns Plex's dates (seconds, 2020-01-31, -30d) into seconds.
func dateValue(v string) string {
	if t, err := time.Parse("2006-01-02", v); err == nil {
		return text(t.Unix())
	}
	units := map[byte]time.Duration{'m': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour, 'w': 7 * 24 * time.Hour, 'o': 30 * 24 * time.Hour, 'y': 365 * 24 * time.Hour}
	if len(v) > 2 && v[0] == '-' {
		tail := v[len(v)-1]
		digits := v[1 : len(v)-1]
		if strings.HasSuffix(v, "mon") {
			tail, digits = 'o', v[1:len(v)-3]
		}
		if n, err := strconv.Atoi(digits); err == nil && units[tail] > 0 {
			return text(time.Now().Add(-time.Duration(n) * units[tail]).Unix())
		}
	}
	return v
}

func (c condition) matches(it dto.BaseItemDto) bool {
	have := c.field.values(it)
	if c.op == "<<" || c.op == ">>" || c.kind != "string" && (c.op == "<" || c.op == ">") {
		if len(have) == 0 || len(c.values) == 0 {
			return false
		}
		a, err1 := strconv.ParseFloat(have[0], 64)
		b, err2 := strconv.ParseFloat(c.values[0], 64)
		if err1 != nil || err2 != nil {
			return false
		}
		switch c.op {
		case "<<":
			return a < b
		case ">>":
			return a > b
		case "<":
			return a <= b
		}
		return a >= b
	}
	hit := false
	for _, h := range have {
		h = strings.ToLower(h)
		for _, v := range c.values {
			switch {
			case c.listed || c.kind != "string" || c.op == "=" || c.op == "!=":
				hit = hit || h == v
			case c.op == "<":
				hit = hit || strings.HasPrefix(h, v)
			case c.op == ">":
				hit = hit || strings.HasSuffix(h, v)
			default:
				hit = hit || strings.Contains(h, v)
			}
		}
	}
	return hit != strings.HasPrefix(c.op, "!")
}

func (s *Server) filter(items []dto.BaseItemDto, q url.Values) []dto.BaseItemDto {
	conds := s.conditions(q)
	if len(conds) == 0 {
		return items
	}
	return slices.DeleteFunc(slices.Clone(items), func(it dto.BaseItemDto) bool {
		for _, c := range conds {
			if !c.matches(it) {
				return true
			}
		}
		return false
	})
}

// categories are tiles of a library's genres with a picture from each.
func (s *Server) categories(w http.ResponseWriter, r *http.Request, sec section) {
	items, err := s.sectionItems(r, sec, "")
	if err != nil {
		failWith(w, err)
		return
	}
	art := map[string]string{}
	var names []string
	for _, it := range items {
		for _, g := range it.Genres {
			old, known := art[g]
			if !known {
				names = append(names, g)
			}
			if old == "" {
				art[g] = s.metadata(it, view{}).str("art")
			}
		}
	}
	slices.SortFunc(names, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	c := s.secondary(sec, "")
	for _, g := range names {
		d := el("Directory").set("type", "directory").set("key", sec.path()+"/all?genre="+text(s.ids.num("genre:"+strings.ToLower(g)))).set("title", g)
		if art[g] != "" {
			d.set("thumb", "/photo/:/transcode?width=2560&height=1440&url="+url.QueryEscape(art[g]))
		}
		c.add(d)
	}
	reply(w, r, c)
}

func (s *Server) secondary(sec section, title string) *node {
	return container().set("allowSync", false).set("art", "/:/resources/"+sec.kind+"-fanart.jpg").set("content", "secondary").set("identifier", libraryID).
		set("thumb", "/:/resources/"+sec.kind+".png").set("title1", sec.title).opt("title2", title).set("viewGroup", "secondary")
}

func (s *Server) filterNodes(sec section) []*node {
	var out []*node
	for _, f := range fields {
		if f.listed || f.key == "unwatched" && sec.kind == "movie" || f.key == "unwatchedLeaves" && sec.kind == "show" {
			out = append(out, el("Filter").set("filter", f.key).set("filterType", f.kind).set("key", sec.path()+"/"+f.key).set("title", f.title).set("type", "filter"))
		}
	}
	return out
}

func sortNodes(sec section) []*node {
	var out []*node
	for _, o := range orderings {
		d := el("Directory")
		if o.key == "titleSort" {
			d.set("default", "asc")
		}
		d.set("defaultDirection", o.dir).set("descKey", o.key+":desc")
		if o.key == "titleSort" {
			d.set("firstCharacterKey", sec.path()+"/firstCharacter")
		}
		out = append(out, d.set("key", o.key).set("title", o.title))
	}
	return out
}

// handleValues lists what a section can be filtered or sorted by.
func (s *Server) handleValues(w http.ResponseWriter, r *http.Request) {
	sec, ok := s.findSection(w, r)
	if !ok {
		return
	}
	what := pathVar(r, "what")
	switch what {
	case "filters":
		list := s.filterNodes(sec)
		for _, n := range list {
			n.xml, n.json = "Directory", "Directory"
		}
		reply(w, r, s.secondary(sec, "").add(list...))
		return
	case "sorts":
		reply(w, r, s.secondary(sec, "").add(sortNodes(sec)...))
		return
	case "collections", "collection":
		s.handleSectionCollections(w, r)
		return
	case "onDeck":
		s.sectionHub(w, r, sec, "continue")
		return
	case "categories":
		s.categories(w, r, sec)
		return
	case "folder":
		// mediastorm's libraries have no folders to browse: the titles.
		items, err := s.sectionItems(r, sec, "")
		if err != nil {
			failWith(w, err)
			return
		}
		arrange(items, "titleSort")
		s.page(w, r, s.sectionHead(sec, "By Folder"), items, func(dto.BaseItemDto) view { return view{section: sec} })
		return
	}
	f, ok := findField(what)
	if !ok || !f.listed && what != "firstCharacter" {
		reply(w, r, s.secondary(sec, what))
		return
	}
	items, err := s.sectionItems(r, sec, param(r, "type"))
	if err != nil {
		failWith(w, err)
		return
	}
	counts := map[string]int{}
	var names []string
	for _, it := range s.filter(items, r.URL.Query()) {
		for _, v := range f.values(it) {
			if counts[v]++; counts[v] == 1 {
				names = append(names, v)
			}
		}
	}
	slices.SortFunc(names, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	if f.kind == "integer" {
		slices.Reverse(names)
	}
	c := s.secondary(sec, "By "+f.title)
	for _, name := range names {
		if what == "firstCharacter" {
			c.add(el("Directory").set("size", counts[name]).set("key", strings.ReplaceAll(name, "#", "%23")).set("title", name))
			continue
		}
		key := name
		if f.kind == "string" && what != "contentRating" {
			key = text(s.ids.num(what + ":" + strings.ToLower(name)))
		} else {
			key = url.QueryEscape(key)
		}
		c.add(el("Directory").set("fastKey", sec.path()+"/all?"+what+"="+key).set("key", key).set("title", name).set("type", what))
	}
	s.pageInfo(w, r, c, len(names), 0)
	reply(w, r, c)
}
