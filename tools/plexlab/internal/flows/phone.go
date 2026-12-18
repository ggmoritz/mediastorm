package flows

import (
	"net/http"
	"strconv"
	"strings"

	"plexlab/internal/tree"
)

func init() {
	register("phone", "what the Android app asks from start to after playing", phone)
}

// phone repeats, with the same parameters, what Plex for Android asked a real
// server: after signing in, for a library, a detail page, a play queue and
// the conversion, and when a title ends. Its answers must not be errors.
func phone(t *T) {
	r, err := t.C.Do(t, http.MethodPut, "/updater/check", query("download", "0"), nil)
	t.Check("APP-update", err == nil && r.Status == 200, "PUT /updater/check answers 200 (%v)", statusOf(r, err))
	t.Tree("APP-update", "/updater/status")

	l := library(t)
	for _, sec := range []string{l.movies, l.shows} {
		hubs := t.Tree("APP-hubs", "/hubs/sections/"+sec, "count", "20", "includeAnniversaryReleases", "1", "includeLibraryPlaylists", "1",
			"includeMyMixes", "1", "includeStations", "1", "excludeFields", "file,tagline,summary",
			"excludeElements", "Actor,Collection,Country,Director,Label,Location,Mood,Part,Producer,Similar,Photo,Vast,Topic,Writer").Children["Hub"]
		t.Check("APP-hubs", len(hubs) > 0, "library %s has hubs with the app's parameters", sec)
		t.Tree("APP-prefs", "/library/sections/"+sec+"/prefs")
	}
	show := "/library/metadata/" + l.show.Str("ratingKey")
	t.Tree("APP-detail", show, "includeExtras", "1", "includeOnDeck", "1", "includeRelated", "1", "includeRelatedCount", "15",
		"includeReviews", "1", "includeExternalMetadata", "1")
	t.Check("APP-detail", len(t.Tree("APP-detail", show+"/children").Items()) > 0, "the show page lists its seasons")

	found := false
	for _, res := range t.Tree("APP-search", "/library/search", "query", "Sintel", "limit", "100",
		"searchTypes", "availabilityPlatforms,categories,livetv,movies,music,otherVideos,people,photos,tvod,tv").Children["SearchResult"] {
		for _, it := range res.Items() { // Metadata in JSON, Video in XML
			found = found || it.Str("ratingKey") == l.byGuid[sintel].Str("ratingKey")
		}
	}
	t.Check("APP-search", found, "the app's search finds Sintel")

	film := l.key(t, steel)
	page := t.Tree("APP-detail", film, "includeExtras", "1", "includeOnDeck", "1", "includeRelated", "1", "includeRelatedCount", "15",
		"includeReviews", "1", "includeExternalMetadata", "1", "checkFiles", "1").Items()
	t.Need("APP-detail", len(page) == 1 && page[0].First("Media") != nil, "the detail page has the title with its versions")

	id := t.Tree("CON-01", "/identity").Str("machineIdentifier")
	r, err = t.C.Do(t, http.MethodPost, "/playQueues", query("includeChapters", "1", "continuous", "1", "type", "video", "own", "1", "repeat", "0", "shuffle", "0",
		"includeMarkers", "1", "includeGeolocation", "1", "includeExternalMedia", "1",
		"uri", "server://"+id+"/com.plexapp.plugins.library"+film), nil)
	t.Need("APP-queue", err == nil && r.Status == 200, "the app's play queue is created (%v)", statusOf(r, err))
	q, err := tree.Parse(r.Body)
	t.Check("APP-queue", err == nil && len(q.Items()) > 0 && q.Items()[0].Str("key") == film, "the queue starts with the title")
	// At the end of a title the app reads the queue around the next item.
	again := t.Tree("APP-queue", "/playQueues/"+q.Str("playQueueID"), "center", q.Str("playQueueSelectedItemID"), "own", "1", "includeChapters", "1",
		"includeMarkers", "1", "includeGeolocation", "1", "includeExternalMedia", "1")
	t.Check("APP-queue", keys(again.Items()) == keys(q.Items()), "the queue reads back around its item")
	// The player's background takes its colours from the picture.
	blur := t.Tree("APP-blur", "/service/ultrablur/colors", "url", page[0].Str("thumb")).First("UltraBlurColors")
	for _, corner := range []string{"topLeft", "topRight", "bottomRight", "bottomLeft"} {
		v := blur.Str(corner)
		_, err := strconv.ParseUint(v, 16, 32)
		t.Check("APP-blur", len(v) == 6 && err == nil, "the background has a colour %s (%q)", corner, v)
	}
	t.Tree("APP-detail", film, "checkFiles", "1", "includeChapters", "1", "includeMarkers", "1")

	c := convert(t, film, "hls", map[string]string{"directStream": "0", "subtitleSize": "0", "mediaBufferSize": "50000", "videoQuality": "100",
		"videoResolution": "", "maxVideoBitrate": "", "autoAdjustSubtitle": "1", "boostDialog": "0", "normalizeLoudness": "0",
		"subtitles": "auto", "advancedSubtitles": "text", "copyts": ""})
	segs := c.open()
	s, err := bare(t, segs[0].url)
	t.Check("APP-play", err == nil && s.Status == 200 && len(s.Body) > 0, "the first segment loads (%v)", statusOf(s, err))
	c.stop()

	// After the end: related titles after a film, nothing after an episode.
	after := t.Tree("APP-postplay", "/hubs/metadata/"+strings.TrimPrefix(film, "/library/metadata/")+"/postplay")
	for _, h := range after.Children["Hub"] {
		t.Check("APP-postplay", h.Str("hubIdentifier") != "" && h.Str("type") == "movie", "a hub after a film has movies (%s, %s)", h.Str("hubIdentifier"), h.Str("type"))
	}
	eps := t.Tree("LIB-14", "/library/metadata/"+l.show.Str("ratingKey")+"/allLeaves").Items()
	t.Need("LIB-14", len(eps) > 0, "the show has episodes")
	// After an episode of a started show comes the episode it goes on with,
	// unless that is the same one: with 1x1 watched, 1x2.
	byIndex := map[string]string{}
	for _, e := range eps {
		byIndex[e.Str("parentIndex")+"x"+e.Str("index")] = e.Str("ratingKey")
	}
	t.Need("LIB-14", byIndex["1x1"] != "" && byIndex["1x2"] != "" && byIndex["1x3"] != "", "the show has 1x1 to 1x3")
	mark := func(p, key string) {
		r, err := t.C.Get(t, p, query("identifier", "com.plexapp.plugins.library", "key", key))
		t.Need("SES-scrobble", err == nil && r.Status == 200, "%s answers 200", p)
	}
	for _, e := range eps { // the show from the start, nothing watched
		mark("/:/unscrobble", e.Str("ratingKey"))
	}
	mark("/:/scrobble", byIndex["1x1"])
	upNext := func(key string) []*tree.Node {
		var next []*tree.Node
		for _, h := range t.Tree("APP-postplay", "/hubs/metadata/"+key+"/postplay").Children["Hub"] {
			t.Check("APP-postplay", h.Str("hubIdentifier") == "tv.upnext" && h.Str("type") == "episode", "after an episode comes Up Next (%s)", h.Str("hubIdentifier"))
			next = append(next, h.Items()...)
		}
		return next
	}
	next := upNext(byIndex["1x3"])
	t.Check("APP-postplay", len(next) == 1 && next[0].Str("ratingKey") == byIndex["1x2"], "after 1x3 comes 1x2 (got %d: %s)", len(next), keys(next))
	next = upNext(byIndex["1x2"])
	t.Check("APP-postplay", len(next) == 0, "after 1x2 comes nothing when it is next itself (got %s)", keys(next))
	mark("/:/unscrobble", byIndex["1x1"])

	// "Watch" on a show plays its next episode; the app first asks for
	// direct play, which needs the file itself.
	ep := "/library/metadata/" + eps[0].Str("ratingKey")
	d := t.Tree("APP-direct", "/video/:/transcode/universal/decision", "directPlay", "1", "directStream", "1", "directStreamAudio", "1",
		"protocol", "hls", "fastSeek", "1", "path", ep, "session", t.Session(), "mediaIndex", "0", "partIndex", "0", "mediaBufferSize", "50000",
		"hasMDE", "1", "subtitleSize", "0", "videoQuality", "100", "videoResolution", "", "audioBoost", "100", "autoAdjustSubtitle", "1",
		"boostDialog", "0", "normalizeLoudness", "0", "subtitles", "none", "location", "lan")
	items := d.Items()
	t.Need("APP-direct", len(items) == 1 && items[0].First("Media").First("Part") != nil, "the decision names the episode's part (%s)", d.Str("generalDecisionText"))
	part := items[0].First("Media").First("Part")
	if part.Str("decision") != "directplay" {
		t.Skip("the episode is converted for this app (%s), not played directly", part.Str("decision"))
		return
	}
	r, err = t.C.Do(t, http.MethodGet, part.Str("key"), nil, map[string]string{"Range": "bytes=0-99"})
	t.Check("APP-direct", err == nil && r.Status == 206 && len(r.Body) == 100, "the episode's file loads in pieces (%v)", statusOf(r, err))
}
