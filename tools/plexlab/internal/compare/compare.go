// Package compare sends the same requests to the real server and to the
// server under test and compares the form of the answers (package shape), the
// status and the kind of content. Requests come from recordings of real apps,
// so a recorded app session is a regression test from then on.
package compare

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"

	"plexlab/internal/plex"
	"plexlab/internal/record"
	"plexlab/internal/schema"
	"plexlab/internal/shape"
	"plexlab/internal/tree"
)

// Request is one request to compare, in terms of the reference's ids.
type Request struct {
	App    string
	Path   string
	Query  url.Values
	Accept string
}

// Template names the request in reports and allowlists: ids replaced by {}.
func (r Request) Template() string {
	return reID.ReplaceAllString(r.Path, "/{}")
}

var reID = regexp.MustCompile(`/\d+(,\d+)*`)

// Issue is one difference.
type Issue struct {
	Request string // template
	ID      string // "<kind> <path>", what an allowlist names
	Msg     string
	Apps    []string
}

// skipped are requests that start, stop or change something, or whose answer
// is not a document.
var skipped = regexp.MustCompile(`^/(:/(scrobble|unscrobble|timeline|progress|rate|websocket|eventsource)|video/|photo/|library/parts/|log|web/|playQueues)|/thumb/|/art/|/file|/composite/|/clearLogo/`)

// FromRecording turns a recording into requests: every distinct GET of a
// document, with the app's Accept header and parameters.
func FromRecording(dir string) ([]Request, error) {
	ex, err := record.Read(dir)
	if err != nil {
		return nil, err
	}
	var out []Request
	seen := map[string]bool{}
	for _, e := range ex {
		if e.Method != http.MethodGet || e.Status != http.StatusOK || skipped.MatchString(e.Path) || len(e.Frames) > 0 {
			continue
		}
		q, err := url.ParseQuery(e.Query)
		if err != nil {
			continue
		}
		q.Del("X-Plex-Token")
		app := "web"
		for _, a := range plex.Apps {
			if a.Headers["X-Plex-Product"] == e.Headers["X-Plex-Product"] || strings.HasPrefix(e.App, a.Headers["X-Plex-Product"]) {
				app = a.Name
			}
		}
		r := Request{App: app, Path: e.Path, Query: q, Accept: e.Headers["Accept"]}
		k := r.App + r.Template() + paramNames(q) + r.Accept
		if !seen[k] {
			seen[k] = true
			out = append(out, r)
		}
	}
	return out, nil
}

func paramNames(q url.Values) string {
	var l []string
	for k := range q {
		l = append(l, k)
	}
	sort.Strings(l)
	return strings.Join(l, "&")
}

// Builtin is the list of documents every app needs, for both formats.
func Builtin(m *Map) []Request {
	var out []Request
	add := func(path string, kv ...string) {
		q := url.Values{}
		for i := 0; i+1 < len(kv); i += 2 {
			q.Set(kv[i], kv[i+1])
		}
		out = append(out, Request{App: "web", Path: path, Query: q, Accept: "application/json"}, Request{App: "androidtv", Path: path, Query: q, Accept: "application/xml"})
	}
	for _, p := range []string{"/", "/identity", "/media/providers", "/library/sections", "/library/sections/all", "/hubs", "/hubs/promoted", "/hubs/continueWatching", "/:/prefs", "/activities", "/playlists", "/status/sessions", "/livetv/dvrs"} {
		add(p)
	}
	add("/hubs/search", "query", "sin", "limit", "10")
	for _, s := range m.Sections {
		for _, sub := range []string{"", "/all", "/filters", "/sorts", "/firstCharacter", "/collections", "/genre", "/recentlyAdded", "/onDeck"} {
			add("/library/sections/" + s + sub)
		}
		add("/hubs/sections/" + s)
		add("/library/sections/"+s+"/all", "X-Plex-Container-Start", "0", "X-Plex-Container-Size", "2", "includeGuids", "1")
	}
	for _, id := range m.Items {
		add("/library/metadata/"+id, "includeExtras", "1", "includeRelated", "1", "includeOnDeck", "1", "includeChapters", "1", "includeMarkers", "1", "includePreferences", "1", "checkFiles", "1")
		add("/hubs/metadata/" + id + "/related")
		if m.Parents[id] {
			add("/library/metadata/" + id + "/children")
		}
	}
	return out
}

// Map translates the reference's ids into the tested server's. Items are
// matched by what they are: external id, season and episode number.
type Map struct {
	Sections []string // reference section keys
	Items    []string // one reference item of every kind
	Parents  map[string]bool
	section  map[string]string
	item     map[string]string
}

// NewMap reads both libraries.
func NewMap(ctx context.Context, ref, got *plex.Client) (*Map, error) {
	m := &Map{Parents: map[string]bool{}, section: map[string]string{}, item: map[string]string{}}
	a, err := index(ctx, ref)
	if err != nil {
		return nil, fmt.Errorf("reference: %w", err)
	}
	b, err := index(ctx, got)
	if err != nil {
		return nil, fmt.Errorf("tested server: %w", err)
	}
	kinds := map[string]int{}
	for _, k := range a.order {
		ra, rb := a.ids[k], b.ids[k]
		if rb == "" {
			return nil, fmt.Errorf("the tested server has no %s", k)
		}
		if strings.HasPrefix(k, "section ") {
			m.section[ra] = rb
			m.Sections = append(m.Sections, ra)
			continue
		}
		m.item[ra] = rb
		kind := a.kind[k]
		if kinds[kind]++; kinds[kind] == 1 || kind == "movie" {
			m.Items = append(m.Items, ra)
		}
		m.Parents[ra] = kind == "show" || kind == "season"
	}
	return m, nil
}

type listing struct {
	ids, kind map[string]string
	order     []string
}

func index(ctx context.Context, c *plex.Client) (*listing, error) {
	l := &listing{ids: map[string]string{}, kind: map[string]string{}}
	get := func(path string, q url.Values) (*tree.Node, error) {
		r, err := c.Get(ctx, path, q)
		if err != nil {
			return nil, err
		}
		if r.Status != http.StatusOK {
			return nil, fmt.Errorf("%s: status %d", path, r.Status)
		}
		return tree.Parse(r.Body)
	}
	add := func(name, id, kind string) {
		if l.ids[name] == "" {
			l.ids[name], l.kind[name] = id, kind
			l.order = append(l.order, name)
		}
	}
	secs, err := get("/library/sections", nil)
	if err != nil {
		return nil, err
	}
	for _, d := range secs.Children["Directory"] {
		if t := d.Str("type"); t != "movie" && t != "show" || l.ids["section "+d.Str("type")] != "" {
			continue
		}
		add("section "+d.Str("type"), d.Str("key"), "section")
		all, err := get("/library/sections/"+d.Str("key")+"/all", url.Values{"includeGuids": {"1"}})
		if err != nil {
			return nil, err
		}
		for _, it := range all.Items() {
			name := it.Str("type") + " " + it.Str("title")
			for _, g := range it.Children["Guid"] {
				if strings.HasPrefix(g.Str("id"), "tmdb://") {
					name = it.Str("type") + " " + g.Str("id")
				}
			}
			add(name, it.Str("ratingKey"), it.Str("type"))
			if it.Str("type") != "show" {
				continue
			}
			seasons, err := get("/library/metadata/"+it.Str("ratingKey")+"/children", nil)
			if err != nil {
				return nil, err
			}
			for _, s := range seasons.Items() {
				if !s.Has("ratingKey") { // "All episodes"
					continue
				}
				add(name+" season "+s.Str("index"), s.Str("ratingKey"), "season")
				eps, err := get("/library/metadata/"+s.Str("ratingKey")+"/children", nil)
				if err != nil {
					return nil, err
				}
				for _, e := range eps.Items() {
					add(name+" season "+s.Str("index")+" episode "+e.Str("index"), e.Str("ratingKey"), "episode")
				}
			}
		}
	}
	return l, nil
}

var reMeta = regexp.MustCompile(`/metadata/(\d+(?:,\d+)*)`)
var reSection = regexp.MustCompile(`/sections/(\d+)`)

// Translate rewrites a path or parameter; ok is false when an id is unknown.
func (m *Map) Translate(s string) (string, bool) {
	ok := true
	s = reMeta.ReplaceAllStringFunc(s, func(p string) string {
		ids := strings.Split(strings.TrimPrefix(p, "/metadata/"), ",")
		for i, id := range ids {
			n, known := m.item[id]
			ok = ok && known
			ids[i] = n
		}
		return "/metadata/" + strings.Join(ids, ",")
	})
	s = reSection.ReplaceAllStringFunc(s, func(p string) string {
		n, known := m.section[strings.TrimPrefix(p, "/sections/")]
		ok = ok && known
		return "/sections/" + n
	})
	return s, ok
}

// Run compares all requests. Differences the API document has with the real
// server are learned from the reference and not held against the tested one.
func Run(ctx context.Context, ref, got func(app string) *plex.Client, m *Map, reqs []Request, spec *schema.Spec) (issues []Issue, compared int, err error) {
	byKey := map[string]*Issue{}
	var order []string
	report := func(r Request, id, msg string) {
		k := r.Template() + "\x00" + id
		if byKey[k] == nil {
			byKey[k] = &Issue{Request: r.Template(), ID: id, Msg: msg}
			order = append(order, k)
		}
		if i := byKey[k]; len(i.Apps) == 0 || i.Apps[len(i.Apps)-1] != r.App {
			i.Apps = append(i.Apps, r.App)
		}
	}
	for _, r := range reqs {
		path, ok := m.Translate(r.Path)
		if !ok {
			continue
		}
		q := url.Values{}
		for k, vs := range r.Query {
			for _, v := range vs {
				v, ok2 := m.Translate(v)
				ok = ok && ok2
				q.Add(k, v)
			}
		}
		if !ok {
			continue
		}
		accept := map[string]string{"Accept": r.Accept}
		a, err := ref(r.App).Do(ctx, http.MethodGet, r.Path, r.Query, accept)
		if err != nil {
			return nil, compared, fmt.Errorf("reference: %w", err)
		}
		b, err := got(r.App).Do(ctx, http.MethodGet, path, q, accept)
		if err != nil {
			report(r, "no answer", err.Error())
			continue
		}
		compared++
		if a.Status != b.Status {
			report(r, "status", fmt.Sprintf("is %d, the reference answers %d", b.Status, a.Status))
			continue
		}
		if ca, cb := class(a), class(b); ca != cb {
			report(r, "content", fmt.Sprintf("is %s, the reference sends %s", cb, ca))
			continue
		}
		na, erra := tree.Parse(a.Body)
		nb, errb := tree.Parse(b.Body)
		if erra != nil {
			continue
		}
		if errb != nil {
			report(r, "parse", errb.Error())
			continue
		}
		for _, i := range shape.Compare(na, nb) {
			report(r, i.ID(), i.Msg)
		}
		if class(b) == "json" && spec != nil {
			known := map[string]bool{}
			was, _ := spec.Check(http.MethodGet, r.Path, a.Status, a.Body)
			for _, i := range was {
				known[i.Path] = true
			}
			now, _ := spec.Check(http.MethodGet, path, b.Status, b.Body)
			for _, i := range now {
				if !known[i.Path] {
					report(r, "schema "+i.Path, i.Msg)
				}
			}
		}
	}
	for _, k := range order {
		issues = append(issues, *byKey[k])
	}
	return issues, compared, nil
}

func class(r *plex.Response) string {
	ct := r.Header.Get("Content-Type")
	for _, c := range []string{"json", "xml", "html", "image"} {
		if strings.Contains(ct, c) {
			return c
		}
	}
	return ct
}

// Allow filters issues by an allowlist: lines "<request> | <id> | <reason>",
// "*" matching any text. It returns the rest and the lines nothing matched.
func Allow(issues []Issue, file string) (rest []Issue, stale []string, err error) {
	f, err := os.Open(file)
	if os.IsNotExist(err) {
		return issues, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	type rule struct {
		req, id *regexp.Regexp
		line    string
		used    bool
	}
	var rules []*rule
	glob := func(s string) *regexp.Regexp {
		return regexp.MustCompile("^" + strings.ReplaceAll(regexp.QuoteMeta(strings.TrimSpace(s)), `\*`, ".*") + "$")
	}
	for sc := bufio.NewScanner(f); sc.Scan(); {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		p := strings.SplitN(line, "|", 3)
		if len(p) != 3 || strings.TrimSpace(p[2]) == "" {
			return nil, nil, fmt.Errorf("%s: %q needs request | difference | reason", file, line)
		}
		rules = append(rules, &rule{req: glob(p[0]), id: glob(p[1]), line: line})
	}
	for _, i := range issues {
		ok := false
		for _, r := range rules {
			if r.req.MatchString(i.Request) && r.id.MatchString(i.ID) {
				ok, r.used = true, true
			}
		}
		if !ok {
			rest = append(rest, i)
		}
	}
	for _, r := range rules {
		if !r.used {
			stale = append(stale, r.line)
		}
	}
	return rest, stale, nil
}
