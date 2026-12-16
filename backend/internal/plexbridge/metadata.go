package plexbridge

import (
	"context"
	"hash/fnv"
	"net/http"
	"net/url"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"novastream/internal/jellyfinbridge"
	"novastream/internal/jellyfinbridge/dto"
)

// Translation of the core's items into Plex metadata.

const libraryID = "com.plexapp.plugins.library"

// view is what a conversion needs to know besides the item.
type view struct {
	section section
	// rich adds what only detail pages carry.
	rich bool
	// sources are the item's playable versions, when known with their streams.
	sources []dto.MediaSourceInfo
	// req lets a show ask the core for what its item does not tell.
	req *http.Request
}

func (s *Server) itemKey(guid string) string {
	return "/library/metadata/" + strconv.FormatInt(s.ids.num(guid), 10)
}

func text(n int64) string { return strconv.FormatInt(n, 10) }

// version turns an image tag into the number at the end of a picture path.
func version(tag string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(tag))
	return strconv.FormatUint(uint64(h.Sum32()), 10)
}

func millis(ticks *int64) int64 {
	if ticks == nil {
		return 0
	}
	return *ticks / 10000
}

func deref(n *int) int {
	if n == nil {
		return 0
	}
	return *n
}

func unix(t *time.Time) int64 {
	if t == nil || t.Year() < 1971 {
		return 0
	}
	return t.Unix()
}

// metadata converts a movie, show, season, episode or recording.
func (s *Server) metadata(it dto.BaseItemDto, v view) *node {
	key := s.itemKey(it.ID)
	n := &node{xml: "Video", json: "Metadata"}
	kind := "movie"
	switch it.Type {
	case dto.KindSeries:
		n.xml, kind = "Directory", "show"
	case dto.KindSeason:
		n.xml, kind = "Directory", "season"
	case dto.KindEpisode:
		kind = "episode"
	}
	own := key
	if n.xml == "Directory" {
		own += "/children"
	}
	num := text(s.ids.num(it.ID))
	n.set("ratingKey", num).set("key", own)
	seriesKey, seasonKey := "", ""
	if it.SeriesID != "" {
		seriesKey = s.itemKey(it.SeriesID)
	}
	if it.SeasonID != "" {
		seasonKey = s.itemKey(it.SeasonID)
	}
	switch kind {
	case "season":
		if it.SeriesID != "" {
			n.set("parentRatingKey", text(s.ids.num(it.SeriesID)))
			n.set("parentGuid", "local://"+text(s.ids.num(it.SeriesID)))
		}
	case "episode":
		if it.SeasonID != "" {
			n.set("parentRatingKey", text(s.ids.num(it.SeasonID)))
			n.set("parentGuid", "local://"+text(s.ids.num(it.SeasonID)))
		}
		if it.SeriesID != "" {
			n.set("grandparentRatingKey", text(s.ids.num(it.SeriesID)))
			n.set("grandparentGuid", "local://"+text(s.ids.num(it.SeriesID)))
		}
	}
	n.set("guid", "local://"+num)
	if len(it.Studios) > 0 {
		n.opt("studio", it.Studios[0].Name)
	}
	n.set("type", kind).set("title", it.Name)
	n.opt("originalTitle", it.OriginalTitle)
	if sortName := strings.TrimSpace(it.SortName); sortName != "" && !strings.EqualFold(sortName, it.Name) {
		n.set("titleSort", sortName)
	}
	switch kind {
	case "season":
		n.opt("parentKey", seriesKey).opt("parentTitle", it.SeriesName)
	case "episode":
		n.opt("grandparentKey", seriesKey).opt("parentKey", seasonKey)
		n.opt("grandparentTitle", it.SeriesName).opt("parentTitle", seasonTitle(it))
	}
	if v.section.num != 0 {
		n.set("librarySectionTitle", v.section.title).set("librarySectionID", v.section.num).set("librarySectionKey", v.section.path())
	}
	n.opt("contentRating", it.OfficialRating).set("summary", it.Overview)
	switch kind {
	case "show":
		n.set("index", 1)
	case "season":
		n.set("index", deref(it.IndexNumber)).set("parentIndex", 1)
	case "episode":
		n.set("index", deref(it.IndexNumber)).set("parentIndex", deref(it.ParentIndexNumber))
	}
	if it.CriticRating != nil && *it.CriticRating > 0 {
		image := "rottentomatoes://image.rating.rotten"
		if *it.CriticRating >= 60 {
			image = "rottentomatoes://image.rating.ripe"
		}
		n.set("rating", *it.CriticRating/10).set("ratingImage", image)
	}
	if it.CommunityRating != nil && *it.CommunityRating > 0 {
		n.set("audienceRating", *it.CommunityRating).set("audienceRatingImage", "themoviedb://image.rating")
	}
	watchState(n, it, kind)
	if kind == "show" {
		s.seasonCount(n, it, v.req)
	}
	n.opt("year", deref(it.ProductionYear))
	if len(it.Taglines) > 0 {
		n.opt("tagline", it.Taglines[0])
	}
	s.pictures(n, it, kind)
	// With its versions known, an item is as long as the first one, like on
	// a real server; the core reports the stream played last instead.
	d := millis(it.RunTimeTicks)
	if len(v.sources) > 0 && millis(v.sources[0].RunTimeTicks) > 0 {
		d = millis(v.sources[0].RunTimeTicks)
	}
	if d > 0 && kind != "season" {
		n.set("duration", d)
	}
	if it.PremiereDate != nil && it.PremiereDate.Year() > 1 {
		n.set("originallyAvailableAt", it.PremiereDate.Format("2006-01-02"))
	}
	added := unix(it.DateCreated)
	if added == 0 {
		if added = unix(it.PremiereDate); added == 0 {
			added = s.started.Unix()
		}
	}
	n.set("addedAt", added).set("updatedAt", added)
	if kind == "movie" || kind == "episode" {
		sources := v.sources
		if len(sources) == 0 {
			sources = it.MediaSources
		}
		n.add(s.media(it, sources)...)
	}
	s.tags(n, it, v.rich)
	if v.rich {
		s.chapters(n, it)
	}
	return n
}

// seasonCount tells how many seasons a show has: all of them, and those
// besides its specials. Unknown, it tells none rather than a guess.
func (s *Server) seasonCount(n *node, it dto.BaseItemDto, r *http.Request) {
	c, ok := s.deps.Core.(interface {
		Seasons(ctx context.Context, caller jellyfinbridge.Caller, id string) (all, numbered int, ok bool)
	})
	if !ok || r == nil {
		return
	}
	if all, numbered, ok := c.Seasons(r.Context(), who(r), it.ID); ok {
		n.set("childCount", all).set("seasonCount", numbered)
	}
}

func seasonTitle(it dto.BaseItemDto) string {
	if it.SeasonName != "" {
		return it.SeasonName
	}
	if it.ParentIndexNumber == nil {
		return ""
	}
	if *it.ParentIndexNumber == 0 {
		return "Specials"
	}
	return "Season " + strconv.Itoa(*it.ParentIndexNumber)
}

func watchState(n *node, it dto.BaseItemDto, kind string) {
	u := it.UserData
	if kind == "show" || kind == "season" {
		total := deref(it.RecursiveItemCount)
		if total == 0 {
			total = deref(it.EpisodeCount)
		}
		if total == 0 && kind == "season" {
			total = deref(it.ChildCount)
		}
		if total > 0 { // both numbers or none
			left := total
			if u != nil {
				if u.UnplayedItemCount != nil {
					left = min(*u.UnplayedItemCount, total)
				} else if u.Played {
					left = 0
				}
			}
			n.set("leafCount", total).set("viewedLeafCount", total-left)
		}
		if u != nil {
			n.opt("lastViewedAt", unix(u.LastPlayedDate))
		}
		return
	}
	if u == nil {
		return
	}
	n.opt("viewOffset", u.PlaybackPositionTicks/10000)
	if u.Played {
		n.set("viewCount", max(u.PlayCount, 1))
	}
	if u.Played || u.PlaybackPositionTicks > 0 {
		n.opt("lastViewedAt", unix(u.LastPlayedDate))
	}
}

// pictures names the item's artwork. Every path ends in a number that changes
// with the picture, because apps keep them for long.
func (s *Server) pictures(n *node, it dto.BaseItemDto, kind string) {
	at := func(guid, what, tag string) string {
		if guid == "" || tag == "" {
			return ""
		}
		return s.itemKey(guid) + "/" + what + "/" + version(tag)
	}
	thumb := at(it.ID, "thumb", it.ImageTags[dto.ImagePrimary])
	art := ""
	if len(it.BackdropImageTags) > 0 {
		art = at(it.ID, "art", it.BackdropImageTags[0])
	} else if len(it.ParentBackdropImageTags) > 0 {
		art = at(it.ParentBackdropItemID, "art", it.ParentBackdropImageTags[0])
	}
	series := at(it.SeriesID, "thumb", it.SeriesPrimaryImageTag)
	switch kind {
	case "season":
		if thumb == "" {
			thumb = series
		}
		n.opt("parentThumb", series)
	case "episode":
		if thumb == "" {
			thumb = at(it.ID, "thumb", it.ImageTags[dto.ImageThumb])
		}
		if thumb == "" {
			thumb = series
		}
		n.opt("grandparentThumb", series).opt("parentThumb", series)
		if it.SeriesID != "" {
			n.opt("grandparentArt", art)
		}
	}
	n.opt("thumb", thumb).opt("art", art)
	picture := func(kind, url string) {
		if url != "" {
			n.add(el("Image").set("alt", it.Name).set("type", kind).set("url", url))
		}
	}
	if kind == "episode" {
		picture("coverPoster", series)
		picture("snapshot", thumb)
	} else {
		picture("coverPoster", thumb)
	}
	picture("background", art)
	logo := at(it.ID, "clearLogo", it.ImageTags[dto.ImageLogo])
	if logo == "" {
		logo = at(it.ParentLogoItemID, "clearLogo", it.ParentLogoImageTag)
	}
	picture("clearLogo", logo)
}

func (s *Server) tags(n *node, it dto.BaseItemDto, rich bool) {
	tag := func(element, field, name string) *node {
		t := el(element)
		if rich {
			id := s.ids.num(field + ":" + strings.ToLower(name))
			t.set("id", id).set("filter", field+"="+text(id))
		}
		return t.set("tag", name)
	}
	for _, g := range it.Genres {
		n.add(tag("Genre", "genre", g))
	}
	roles := 0
	for _, p := range it.People {
		switch p.Type {
		case "Director":
			n.add(tag("Director", "director", p.Name))
		case "Writer":
			n.add(tag("Writer", "writer", p.Name))
		case "Producer":
			n.add(tag("Producer", "producer", p.Name))
		case "Actor", "GuestStar":
			if roles++; !rich && roles > 3 {
				continue
			}
			role := tag("Role", "actor", p.Name).opt("role", p.Role)
			if p.PrimaryImageTag != "" && p.ID != "" {
				role.set("thumb", s.itemKey(p.ID)+"/thumb/"+version(p.PrimaryImageTag))
			}
			n.add(role)
		}
	}
	for _, c := range it.ProductionLocations {
		n.add(tag("Country", "country", c))
	}
	for _, name := range []string{"Imdb", "Tmdb", "Tvdb"} {
		for k, v := range it.ProviderIDs {
			if strings.EqualFold(k, name) && v != "" {
				n.add(el("Guid").set("id", strings.ToLower(name)+"://"+v))
			}
		}
	}
}

func (s *Server) chapters(n *node, it dto.BaseItemDto) {
	type chapter struct {
		start int64
		name  string
	}
	var list []chapter
	for _, c := range it.Chapters {
		m, ok := c.(map[string]any)
		if !ok {
			continue
		}
		start, _ := m["StartPositionTicks"].(float64)
		name, _ := m["Name"].(string)
		list = append(list, chapter{int64(start) / 10000, name})
	}
	for i, c := range list {
		end := millis(it.RunTimeTicks)
		if i+1 < len(list) {
			end = list[i+1].start
		}
		n.add(el("Chapter").set("id", s.ids.num(it.ID+"#c"+strconv.Itoa(i))).set("tag", c.name).set("index", i+1).
			set("startTimeOffset", c.start).set("endTimeOffset", end))
	}
}

// --- versions and streams ----------------------------------------------------

// mediaKey names one version of an item. The core's own version ids change
// with every start, the name of a version does not.
func mediaKey(itemID string, sources []dto.MediaSourceInfo, i int) string {
	if i == 0 {
		return itemID + "#v"
	}
	return itemID + "#v:" + sources[i].Name
}

func resolution(width, height int) string {
	switch {
	case width == 0 && height == 0:
		return ""
	case width > 3000 || height > 1600:
		return "4k"
	case width > 1300 || height > 800:
		return "1080"
	case width > 900 || height > 600:
		return "720"
	case height > 500:
		return "576"
	case height > 400:
		return "480"
	}
	return "sd"
}

// frameRate is Plex's name of a frame rate.
func frameRate(fps float64) string {
	switch {
	case fps <= 0:
		return ""
	case fps > 23 && fps < 24.5:
		return "24p"
	case fps >= 24.5 && fps < 25.5:
		return "PAL"
	case fps > 29 && fps < 30.5:
		return "NTSC"
	}
	return strconv.Itoa(int(fps+0.5)) + "p"
}

// codecName is Plex's name of a codec.
func codecName(c string) string {
	switch c = strings.ToLower(c); c {
	case "h265":
		return "hevc"
	case "dts", "dts-hd ma", "dtshd":
		return "dca"
	case "subrip", "webvtt":
		return "srt"
	case "hdmv_pgs_subtitle", "pgssub":
		return "pgs"
	case "dvd_subtitle", "dvdsub":
		return "vobsub"
	case "dvb_subtitle", "dvbsub":
		return "dvb_subtitle"
	}
	return c
}

func containerName(c string) string {
	c = strings.ToLower(strings.TrimPrefix(c, "."))
	if i := strings.IndexByte(c, ','); i > 0 {
		c = c[:i]
	}
	switch c {
	case "matroska", "webm", "":
		return "mkv"
	case "mov", "m4v":
		return "mp4"
	case "ts", "m2ts":
		return "mpegts"
	}
	return c
}

func (s *Server) media(it dto.BaseItemDto, sources []dto.MediaSourceInfo) []*node {
	if len(sources) == 0 {
		sources = []dto.MediaSourceInfo{{ID: it.ID, Container: it.Container}}
	}
	var out []*node
	for i, src := range sources {
		key := mediaKey(it.ID, sources, i)
		id := s.ids.num(key)
		duration := millis(src.RunTimeTicks)
		if duration == 0 {
			duration = millis(it.RunTimeTicks)
		}
		box := containerName(src.Container)
		m, p := el("Media").set("id", id), el("Part").set("id", id)
		m.opt("duration", duration)
		if src.Bitrate != nil {
			m.opt("bitrate", *src.Bitrate/1000)
		}
		ext := box
		if ext == "mpegts" {
			ext = "ts"
		}
		p.set("key", "/library/parts/"+text(id)+"/1/file."+ext).opt("duration", duration)
		name := src.Path
		if name == "" {
			name = it.Name + "." + ext
		}
		p.set("file", "/mediastorm/"+path.Base(strings.ReplaceAll(name, `\`, "/")))
		if src.Size != nil {
			p.opt("size", *src.Size)
		}
		for _, st := range src.MediaStreams {
			describeMedia(m, p, st, src)
			p.add(s.stream(key, st, src))
		}
		m.set("container", box)
		p.set("container", box).set("exists", true).set("accessible", true)
		if i > 0 || len(sources) > 1 {
			m.opt("title", src.Name)
		}
		out = append(out, m.add(p))
	}
	return out
}

func describeMedia(m, p *node, st dto.MediaStream, src dto.MediaSourceInfo) {
	switch st.Type {
	case "Video":
		if m.get("videoCodec") != nil {
			return
		}
		w, h := deref(st.Width), deref(st.Height)
		m.opt("width", w).opt("height", h)
		if w > 0 && h > 0 {
			m.set("aspectRatio", float64(int(float64(w)/float64(h)*100+0.5))/100)
		}
		m.set("videoCodec", codecName(st.Codec)).opt("videoResolution", resolution(w, h))
		if fps := rate(st); fps > 0 {
			m.set("videoFrameRate", frameRate(fps))
		}
		m.opt("videoProfile", strings.ToLower(st.Profile))
		p.opt("videoProfile", strings.ToLower(st.Profile))
	case "Audio":
		if m.get("audioCodec") != nil && !chosen(st, src.DefaultAudioStreamIndex) {
			return
		}
		m.opt("audioChannels", deref(st.Channels)).set("audioCodec", codecName(st.Codec))
	}
}

func rate(st dto.MediaStream) float64 {
	if st.AverageFrameRate != nil && *st.AverageFrameRate > 0 {
		return *st.AverageFrameRate
	}
	if st.RealFrameRate != nil {
		return *st.RealFrameRate
	}
	return 0
}

func chosen(st dto.MediaStream, index *int) bool { return index != nil && *index == st.Index }

func (s *Server) stream(partKey string, st dto.MediaStream, src dto.MediaSourceInfo) *node {
	n := el("Stream").set("id", s.ids.num(partKey+"#s"+strconv.Itoa(st.Index)))
	lang := languageOf(st.Language)
	codec := codecName(st.Codec)
	common := func() {
		n.set("codec", codec).set("index", st.Index)
		if st.BitRate != nil {
			n.opt("bitrate", *st.BitRate/1000)
		}
		if lang.code != "" {
			n.set("language", lang.name).opt("languageTag", lang.tag).set("languageCode", lang.code)
		}
	}
	title := ""
	switch st.Type {
	case "Video":
		n.set("streamType", 1).set("default", true)
		common()
		n.opt("bitDepth", deref(st.BitDepth)).opt("colorPrimaries", st.ColorPrimaries).opt("colorSpace", st.ColorSpace).opt("colorTrc", st.ColorTransfer)
		n.opt("frameRate", rate(st)).opt("height", deref(st.Height))
		if st.Level != nil {
			n.opt("level", int(*st.Level))
		}
		n.opt("profile", strings.ToLower(st.Profile))
		scan := "progressive"
		if st.IsInterlaced {
			scan = "interlaced"
		}
		n.set("scanType", scan).opt("width", deref(st.Width))
		title = resolution(deref(st.Width), deref(st.Height))
		switch title {
		case "4k":
			title = "4K"
		case "", "sd":
			title = "SD"
		default:
			title += "p"
		}
		switch r := st.VideoRangeType; {
		case strings.HasPrefix(r, "DOVI"):
			title += " DoVi"
			n.set("DOVIPresent", true)
		case strings.HasPrefix(r, "HDR10"):
			title += " HDR10"
		case r == "HLG":
			title += " HLG"
		}
		n.set("displayTitle", title).set("extendedDisplayTitle", title+" ("+strings.ToUpper(codec)+strings.TrimRight(" "+st.Profile, " ")+")")
	case "Audio":
		n.set("streamType", 2)
		if chosen(st, src.DefaultAudioStreamIndex) {
			n.set("selected", true)
		}
		n.opt("default", st.IsDefault)
		common()
		n.opt("channels", deref(st.Channels)).opt("audioChannelLayout", st.ChannelLayout).opt("profile", audioProfile(st))
		n.opt("samplingRate", deref(st.SampleRate)).opt("title", st.Title)
		sound := strings.TrimSpace(strings.ToUpper(audioName(codec)) + " " + channels(deref(st.Channels)))
		n.set("displayTitle", lang.name+" ("+sound+")")
		if st.Title != "" {
			n.set("extendedDisplayTitle", st.Title+" ("+lang.name+" "+sound+")")
		} else {
			n.set("extendedDisplayTitle", lang.name+" ("+sound+")")
		}
	case "Subtitle":
		n.set("streamType", 3)
		if chosen(st, src.DefaultSubtitleStreamIndex) {
			n.set("selected", true)
		}
		n.opt("forced", st.IsForced).opt("hearingImpaired", st.IsHearingImpaired)
		common()
		n.opt("title", st.Title)
		if st.IsExternal {
			n.set("key", "/library/streams/"+n.str("id"))
		}
		title = lang.name
		if st.IsForced {
			title += " Forced"
		}
		if st.IsHearingImpaired {
			title += " SDH"
		}
		n.set("displayTitle", title+" ("+strings.ToUpper(codec)+")")
		if st.Title != "" {
			title = st.Title + " (" + title + " " + strings.ToUpper(codec) + ")"
		} else {
			title += " (" + strings.ToUpper(codec) + ")"
		}
		n.set("extendedDisplayTitle", title)
	default:
		return nil
	}
	return n
}

func audioProfile(st dto.MediaStream) string {
	p := strings.ToLower(st.Profile)
	switch {
	case strings.Contains(p, "dts-hd ma"):
		return "ma"
	case strings.Contains(p, "dts-hd hra"):
		return "hra"
	}
	return p
}

func audioName(codec string) string {
	if codec == "dca" {
		return "DTS"
	}
	return codec
}

func channels(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "Mono"
	case 2:
		return "Stereo"
	}
	return strconv.Itoa(n-1) + ".1"
}

// --- detail pages --------------------------------------------------------------

// item fetches one item; rich asks for the version streams too.
func (s *Server) item(r *http.Request, guid string) (dto.BaseItemDto, error) {
	var it dto.BaseItemDto
	err := s.core(r, http.MethodGet, "/items/"+guid, nil, nil, &it)
	return it, err
}

// guid resolves a rating key.
func (s *Server) guid(key string) (string, bool) {
	n, err := strconv.ParseInt(key, 10, 64)
	if err != nil {
		return "", false
	}
	g, ok := s.ids.key(n)
	return g, ok && !strings.ContainsAny(g, "#:")
}

// sourcesOf lists an item's versions, with their streams when they are known
// without searching for the title.
func (s *Server) sourcesOf(r *http.Request, it dto.BaseItemDto) []dto.MediaSourceInfo {
	sources := s.knownSources(r, it)
	for i := range sources {
		s.store.tracks(who(r).Profile.ID, mediaKey(it.ID, sources, i)).apply(&sources[i])
	}
	return sources
}

func (s *Server) knownSources(r *http.Request, it dto.BaseItemDto) []dto.MediaSourceInfo {
	if it.Type != dto.KindMovie && it.Type != dto.KindEpisode && it.Type != dto.KindVideo {
		return nil
	}
	home, _ := s.home(r, it.ID)
	sources := it.MediaSources
	if home.File && len(sources) < 2 {
		var info dto.PlaybackInfoResponse
		if err := s.core(r, http.MethodPost, "/items/"+it.ID+"/playbackinfo", nil, map[string]any{"IsPlayback": false}, &info); err == nil && len(info.MediaSources) > 0 {
			return info.MediaSources
		}
	}
	for i := range sources {
		ask := map[string]any{"IsPlayback": false, "MediaSourceId": sources[i].ID}
		var info dto.PlaybackInfoResponse
		if err := s.core(r, http.MethodPost, "/items/"+it.ID+"/playbackinfo", nil, ask, &info); err == nil && len(info.MediaSources) > 0 && len(info.MediaSources[0].MediaStreams) > 0 {
			name := sources[i].Name
			sources[i] = info.MediaSources[0]
			sources[i].Name = name
		}
		if !home.File {
			break // only the version last played has known streams
		}
	}
	return sources
}

func (s *Server) handleMetadata(w http.ResponseWriter, r *http.Request) {
	c := container().set("allowSync", false).set("identifier", libraryID)
	all := s.sections(r)
	for _, key := range strings.Split(pathVar(r, "ids"), ",") {
		if col, ok := s.findCollection(r, key); ok {
			c.add(s.collectionNode(col, s.collectionHome(r, col), s.members(r, col)))
			continue
		}
		guid, ok := s.guid(key)
		if !ok {
			continue
		}
		it, err := s.item(r, guid)
		if err != nil {
			if _, refused := err.(coreError); refused {
				continue
			}
			failWith(w, err)
			return
		}
		sources := s.sourcesOf(r, it)
		if len(sources) > 0 && len(it.Chapters) == 0 { // known once probed
			if again, err := s.item(r, guid); err == nil {
				it.Chapters = again.Chapters
			}
		}
		sec := s.sectionOf(r, all, it)
		n := s.metadata(it, view{section: sec, rich: true, sources: sources, req: r})
		n.opt("userRating", s.store.rating(who(r).Profile.ID, guid))
		s.extraParts(r, n, it, all)
		c.add(n)
		if sec.num != 0 {
			c.set("librarySectionID", sec.num).set("librarySectionTitle", sec.title).set("librarySectionUUID", sec.uuid())
		}
	}
	if len(c.kids) == 0 {
		fail(w, http.StatusNotFound)
		return
	}
	reply(w, r, c)
}

// onDeck picks the episode a show goes on with: the one played last if it was
// not finished, the first unwatched one after it, or the first.
func onDeck(eps []dto.BaseItemDto) (dto.BaseItemDto, bool) {
	last := -1
	for i, ep := range eps {
		count, at, offset := played(ep)
		if count == 0 && offset == 0 {
			continue
		}
		if last < 0 {
			last = i
		} else if _, newest, _ := played(eps[last]); at >= newest {
			last = i
		}
	}
	if last >= 0 {
		if _, _, offset := played(eps[last]); offset > 0 {
			return eps[last], true
		}
	}
	for _, ep := range eps[last+1:] {
		if unwatched(ep) {
			return ep, true
		}
	}
	if last < 0 && len(eps) > 0 {
		return eps[0], true
	}
	return dto.BaseItemDto{}, false
}

// extraParts adds what a detail page asks for by parameter.
func (s *Server) extraParts(r *http.Request, n *node, it dto.BaseItemDto, all []section) {
	if flag(r, "includeMarkers") && (it.Type == dto.KindMovie || it.Type == dto.KindEpisode) {
		n.add(s.markers(r, it.ID)...)
	}
	if flag(r, "includeOnDeck") && it.Type == dto.KindSeries {
		if next, ok := onDeck(s.episodes(r, it)); ok {
			ep := s.metadata(next, view{section: s.sectionOf(r, all, next), req: r})
			ep.single = true
			deck := el("OnDeck").add(ep)
			deck.single = true
			n.add(deck)
		}
	}
	if flag(r, "includeExtras") {
		e := el("Extras").set("size", 0)
		e.single = true
		n.add(e)
	}
	if flag(r, "includeRelated") {
		rel := el("Related")
		rel.single = true
		if hub := s.similarHub(r, it, all, 12); hub != nil {
			rel.add(hub)
		}
		n.add(rel)
	}
}

func (s *Server) handleChildren(w http.ResponseWriter, r *http.Request) {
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
	sec := s.sectionOf(r, all, it)
	c := container().set("allowSync", false).set("identifier", libraryID).set("key", text(s.ids.num(guid))).set("nocache", true)
	if sec.num != 0 {
		c.set("librarySectionID", sec.num).set("librarySectionTitle", sec.title).set("librarySectionUUID", sec.uuid())
	}
	self := s.metadata(it, view{section: sec, req: r})
	c.opt("thumb", self.str("thumb")).opt("art", self.str("art"))
	what := pathVar(r, "what")
	var items []dto.BaseItemDto
	switch {
	case it.Type == dto.KindSeries && what == "children":
		items, err = s.list(r, "/shows/"+guid+"/seasons", nil)
		c.set("parentIndex", 1).set("parentTitle", it.Name).opt("parentYear", deref(it.ProductionYear)).opt("summary", it.Overview)
		c.set("title1", sec.title).set("title2", it.Name).set("viewGroup", "season")
		if !flag(r, "excludeAllLeaves") && self.num("leafCount") > 0 && len(items) > 1 {
			c.add(el("Directory").set("leafCount", self.num("leafCount")).opt("thumb", self.str("thumb")).set("viewedLeafCount", self.num("viewedLeafCount")).
				set("key", s.itemKey(guid)+"/allLeaves").set("title", "All episodes"))
		}
	case it.Type == dto.KindSeries:
		items, err = s.list(r, "/shows/"+guid+"/episodes", nil)
		c.set("title1", sec.title).set("title2", it.Name).set("viewGroup", "episode")
	case it.Type == dto.KindSeason && what != "allLeaves":
		items, err = s.list(r, "/shows/"+it.SeriesID+"/episodes", url.Values{"SeasonId": {guid}})
		c.set("grandparentRatingKey", s.ids.num(it.SeriesID)).opt("grandparentTitle", it.SeriesName).opt("grandparentThumb", self.str("parentThumb"))
		c.set("parentIndex", deref(it.IndexNumber)).set("parentTitle", it.Name).set("title1", it.SeriesName).set("title2", it.Name).set("viewGroup", "episode")
	}
	if err != nil {
		failWith(w, err)
		return
	}
	extra := len(c.kids)
	start, size := paging(r)
	total := len(items)
	items = cut(items, start, size)
	for _, child := range items {
		c.add(s.metadata(child, view{section: sec, req: r}))
	}
	if extra > 0 && start > 0 {
		c.kids = c.kids[extra:] // the "all episodes" row is on the first page
	}
	s.pageInfo(w, r, c, total, start)
	if it.Type == dto.KindSeries && what == "children" && c.get("size") == nil {
		c.set("size", len(items))
	}
	reply(w, r, c)
}

// list fetches a whole list from the core.
func (s *Server) list(r *http.Request, path string, q url.Values) ([]dto.BaseItemDto, error) {
	var res dto.QueryResult[dto.BaseItemDto]
	err := s.core(r, http.MethodGet, path, q, nil, &res)
	return res.Items, err
}

func (s *Server) markers(r *http.Request, guid string) []*node {
	var res struct{ Items []dto.MediaSegmentDto }
	if err := s.core(r, http.MethodGet, "/mediasegments/"+guid, nil, nil, &res); err != nil {
		return nil
	}
	kinds := map[string]string{"Intro": "intro", "Outro": "credits", "Commercial": "commercial"}
	slices.SortFunc(res.Items, func(a, b dto.MediaSegmentDto) int { return int((a.StartTicks - b.StartTicks) / 10000) })
	var out []*node
	for i, seg := range res.Items {
		if kind := kinds[seg.Type]; kind != "" && seg.EndTicks > seg.StartTicks {
			out = append(out, el("Marker").set("id", s.ids.num(guid+"#m"+strconv.Itoa(i))).set("type", kind).
				set("startTimeOffset", seg.StartTicks/10000).set("endTimeOffset", seg.EndTicks/10000))
		}
	}
	return out
}

// sortBy orders items in place.
func sortBy(items []dto.BaseItemDto, less func(a, b dto.BaseItemDto) int) {
	sort.SliceStable(items, func(i, j int) bool { return less(items[i], items[j]) < 0 })
}
