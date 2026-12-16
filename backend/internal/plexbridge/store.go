package plexbridge

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"novastream/internal/jellyfinbridge/dto"
)

// store keeps what Plex keeps on the server and mediastorm has no place for:
// chosen tracks, titles taken out of Continue Watching, ratings, and ordered
// lists. Keys are "profile|item".
type store struct {
	mu   sync.Mutex
	path string
	data storeData
}

type storeData struct {
	Tracks  map[string]choice  `json:"tracks"`
	Hidden  map[string]int64   `json:"hidden"` // last played (ms) when hidden
	Ratings map[string]float64 `json:"ratings"`
	Lists   []*userList        `json:"lists"`
}

// userList is a playlist or a collection.
type userList struct {
	ID         string      `json:"id"`
	Profile    string      `json:"profile"`
	Collection bool        `json:"collection,omitempty"`
	Section    string      `json:"section,omitempty"` // a collection's library (core ID)
	Title      string      `json:"title"`
	Summary    string      `json:"summary,omitempty"`
	Items      []listEntry `json:"items"`
	Next       int64       `json:"next"`
	Added      int64       `json:"added"`
	Updated    int64       `json:"updated"`
}

type listEntry struct {
	N    int64  `json:"n"`
	Item string `json:"item"`
}

func newStore(path string) *store {
	st := &store{path: path}
	if path != "" {
		if raw, err := os.ReadFile(path); err == nil {
			if err := json.Unmarshal(raw, &st.data); err != nil {
				log.Printf("[plex-bridge] stored choices not read: %v", err)
				st.data = storeData{}
			}
		}
	}
	d := &st.data
	if d.Tracks == nil {
		d.Tracks = map[string]choice{}
	}
	if d.Hidden == nil {
		d.Hidden = map[string]int64{}
	}
	if d.Ratings == nil {
		d.Ratings = map[string]float64{}
	}
	return st
}

// change alters the data and saves it.
func (st *store) change(fn func(d *storeData)) {
	st.mu.Lock()
	defer st.mu.Unlock()
	fn(&st.data)
	if st.path == "" {
		return
	}
	raw, err := json.Marshal(st.data)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(st.path), 0o755)
	}
	if err == nil {
		if err = os.WriteFile(st.path+".tmp", raw, 0o600); err == nil {
			err = os.Rename(st.path+".tmp", st.path)
		}
	}
	if err != nil {
		log.Printf("[plex-bridge] choices not saved: %v", err)
	}
}

func (st *store) tracks(profile, part string) choice {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.data.Tracks[profile+"|"+part]
}

func (st *store) rating(profile, item string) float64 {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.data.Ratings[profile+"|"+item]
}

func (st *store) rate(profile, item string, v float64) {
	st.change(func(d *storeData) {
		if v < 0 {
			delete(d.Ratings, profile+"|"+item)
		} else {
			d.Ratings[profile+"|"+item] = v
		}
	})
}

func lastPlayed(it dto.BaseItemDto) int64 {
	if it.UserData == nil || it.UserData.LastPlayedDate == nil {
		return 0
	}
	return it.UserData.LastPlayedDate.UnixMilli()
}

// hide takes a title out of Continue Watching until it is played again.
func (st *store) hide(profile string, it dto.BaseItemDto) {
	st.change(func(d *storeData) { d.Hidden[profile+"|"+it.ID] = lastPlayed(it) })
}

func (st *store) hidden(profile string, it dto.BaseItemDto) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	at, ok := st.data.Hidden[profile+"|"+it.ID]
	return ok && lastPlayed(it) <= at
}

// lists copies a profile's playlists or collections.
func (st *store) lists(profile string, collections bool) []userList {
	st.mu.Lock()
	defer st.mu.Unlock()
	var out []userList
	for _, l := range st.data.Lists {
		if l.Profile == profile && l.Collection == collections {
			out = append(out, l.copy())
		}
	}
	return out
}

func (l *userList) copy() userList {
	c := *l
	c.Items = slices.Clone(l.Items)
	return c
}

func (l *userList) add(items ...string) {
	for _, it := range items {
		if l.Collection && slices.ContainsFunc(l.Items, func(e listEntry) bool { return e.Item == it }) {
			continue
		}
		l.Next++
		l.Items = append(l.Items, listEntry{l.Next, it})
	}
}

// move puts an entry behind another one, or first (after 0).
func move(items []listEntry, n, after int64) []listEntry {
	from := slices.IndexFunc(items, func(e listEntry) bool { return e.N == n })
	if from < 0 {
		return items
	}
	e := items[from]
	items = slices.Delete(slices.Clone(items), from, from+1)
	to := 0
	if after != 0 {
		to = slices.IndexFunc(items, func(e listEntry) bool { return e.N == after }) + 1
	}
	return slices.Insert(items, to, e)
}

func (st *store) createList(l userList, items []string) userList {
	l.ID, l.Added = randomHex(8), time.Now().Unix()
	l.Updated = l.Added
	l.add(items...)
	st.change(func(d *storeData) { c := l.copy(); d.Lists = append(d.Lists, &c) })
	return l
}

// list finds a list by its ID; fn, if given, changes it.
func (st *store) list(profile, id string, fn func(*userList)) (userList, bool) {
	st.mu.Lock()
	i := slices.IndexFunc(st.data.Lists, func(l *userList) bool { return l.ID == id && l.Profile == profile })
	st.mu.Unlock()
	if i < 0 {
		return userList{}, false
	}
	var out userList
	if fn == nil {
		st.mu.Lock()
		defer st.mu.Unlock()
		if i < len(st.data.Lists) && st.data.Lists[i].ID == id {
			return st.data.Lists[i].copy(), true
		}
		return userList{}, false
	}
	found := false
	st.change(func(d *storeData) {
		for _, l := range d.Lists {
			if l.ID == id && l.Profile == profile {
				fn(l)
				l.Updated = time.Now().Unix()
				out, found = l.copy(), true
			}
		}
	})
	return out, found
}

func (st *store) deleteList(profile, id string) {
	st.change(func(d *storeData) {
		d.Lists = slices.DeleteFunc(d.Lists, func(l *userList) bool { return l.ID == id && l.Profile == profile })
	})
}

// choice holds the tracks picked for a version, by stream index. Apps set them
// with a PUT on the part and only then ask for a decision.
type choice struct {
	Audio    *int `json:"audio,omitempty"`
	Subtitle *int `json:"subtitle,omitempty"` // -1: none
}

// apply puts a choice into a version as its default tracks. A release that
// has changed since may not have the track any more.
func (v choice) apply(src *dto.MediaSourceInfo) {
	has := func(kind string, index int) bool {
		return slices.ContainsFunc(src.MediaStreams, func(st dto.MediaStream) bool { return st.Type == kind && st.Index == index })
	}
	if v.Audio != nil && has("Audio", *v.Audio) {
		n := *v.Audio
		src.DefaultAudioStreamIndex = &n
	}
	if v.Subtitle != nil && (*v.Subtitle < 0 || has("Subtitle", *v.Subtitle)) {
		n := *v.Subtitle
		src.DefaultSubtitleStreamIndex = &n
	}
}

// splitPart takes a version's key apart: the item, and the version's name
// ("" for the first one).
func splitPart(key string) (guid, name string, ok bool) {
	guid, rest, ok := strings.Cut(key, "#v")
	if !ok || strings.Contains(rest, "#s") {
		return "", "", false
	}
	return guid, strings.TrimPrefix(rest, ":"), true
}

// splitStream takes a stream's key apart: its version's key and its index.
func splitStream(key string) (part string, index int, ok bool) {
	i := strings.LastIndex(key, "#s")
	if i < 0 {
		return "", 0, false
	}
	index, err := strconv.Atoi(key[i+2:])
	return key[:i], index, err == nil
}
