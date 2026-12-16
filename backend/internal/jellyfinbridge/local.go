package jellyfinbridge

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"novastream/internal/jellyfinbridge/dto"
	"novastream/models"
	"novastream/services/playback"
)

// Local (and Plex/Jellyfin-synced) libraries are real files with a fixed
// stream path, so they become ordinary Jellyfin libraries. Everything goes
// through mediastorm's library handlers in-process, which apply per-library
// access policy for the caller's account and profile.

const (
	refLocalSeries  = "localseries"
	refLocalSeason  = "localseason"
	localViewPrefix = "lib:"
)

type localLibrary struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"` // movie | show | other
}

type localGroupCache struct {
	mu      sync.Mutex
	entries map[string]localGroupEntry
}

type localGroupEntry struct {
	at     time.Time
	groups []models.LocalMediaItemGroup
}

var localGroups = &localGroupCache{entries: map[string]localGroupEntry{}}

func (s *Server) localLibraries(ctx context.Context, p *principal) []localLibrary {
	if s.deps.Handlers.LocalLibraries == nil {
		return nil
	}
	q := url.Values{"profileId": {p.Profile.ID}}
	var libs []localLibrary
	if _, err := callJSON(s.deps.Handlers.LocalLibraries, internalRequest(ctx, p, http.MethodGet, "/api/library/libraries?"+q.Encode(), nil, nil), &libs); err != nil {
		return nil
	}
	out := libs[:0]
	for _, lib := range libs {
		if lib.Type == "movie" || lib.Type == "show" {
			out = append(out, lib)
		}
	}
	return out
}

func (s *Server) localLibraryGroups(ctx context.Context, p *principal, libraryID string) []models.LocalMediaItemGroup {
	key := p.Profile.ID + "|" + libraryID
	localGroups.mu.Lock()
	if e, ok := localGroups.entries[key]; ok && time.Since(e.at) < viewCacheTTL {
		localGroups.mu.Unlock()
		return e.groups
	}
	localGroups.mu.Unlock()
	if s.deps.Handlers.LocalGroups == nil {
		return nil
	}
	q := url.Values{"profileId": {p.Profile.ID}, "limit": {"100000"}, "offset": {"0"}}
	var res models.LocalMediaGroupListResult
	req := internalRequest(ctx, p, http.MethodGet, "/api/library/libraries/"+url.PathEscape(libraryID)+"/groups?"+q.Encode(), nil, map[string]string{"libraryID": libraryID})
	if _, err := callJSON(s.deps.Handlers.LocalGroups, req, &res); err != nil {
		return nil
	}
	localGroups.mu.Lock()
	for k, e := range localGroups.entries {
		if time.Since(e.at) > viewCacheTTL {
			delete(localGroups.entries, k)
		}
	}
	localGroups.entries[key] = localGroupEntry{at: time.Now(), groups: res.Groups}
	localGroups.mu.Unlock()
	return res.Groups
}

func (s *Server) findLocalGroup(ctx context.Context, p *principal, libraryID, groupID string) (models.LocalMediaItemGroup, bool) {
	for _, g := range s.localLibraryGroups(ctx, p, libraryID) {
		if g.ID == groupID {
			return g, true
		}
	}
	return models.LocalMediaItemGroup{}, false
}

func groupImage(primary, text *models.Image) string {
	if primary != nil && primary.URL != "" {
		return primary.URL
	}
	if text != nil {
		return text.URL
	}
	return ""
}

func groupExternalIDs(g models.LocalMediaItemGroup) map[string]string {
	ids := map[string]string{}
	if g.TMDBID > 0 {
		ids["tmdb"] = strconv.FormatInt(g.TMDBID, 10)
	}
	if g.TVDBID > 0 {
		ids["tvdb"] = strconv.FormatInt(g.TVDBID, 10)
	}
	if g.IMDBID != "" {
		ids["imdb"] = g.IMDBID
	}
	return ids
}

// localTitle describes a group: the details stored with its match, under the
// group's own name, picture and IDs.
func localTitle(g models.LocalMediaItemGroup, file *models.LocalMediaItem, mediaType string) titleInfo {
	var t titleInfo
	if file != nil && file.Metadata != nil {
		t = titleFromMetadata(*file.Metadata)
	}
	t.MediaType, t.Name, t.Overview, t.Year = mediaType, g.Title, g.Overview, g.Year
	t.ExternalIDs, t.Certification = groupExternalIDs(g), g.Certification
	t.Poster, t.Backdrop = groupImage(g.Poster, g.TextPoster), groupImage(g.Backdrop, g.TextBackdrop)
	t.Backdrops, t.trusted = nil, false
	if g.LatestCreatedAt != nil {
		t.AddedAt = *g.LatestCreatedAt
	}
	return t
}

// localRuntime is a file's exact length, when it was probed.
func localRuntime(file models.LocalMediaItem) *int64 {
	if file.Probe == nil || file.Probe.DurationSeconds <= 0 {
		return nil
	}
	return int64Ptr(secondsToTicks(file.Probe.DurationSeconds))
}

// A file can hold several episodes ("S01E05-E06"). Jellyfin lists it once,
// numbered 5-6; Plex lists it once per episode, every entry playing the file.
// The later entries' sources are the file's ID with "#" and the episode.

// localEpisode is one entry of a local season.
type localEpisode struct {
	group    models.LocalMediaEpisodeGroup
	number   int
	end      int    // listed once: the last episode one of its files holds
	part     int    // listed apart: the later episode this entry is (0: the first)
	file     string // the file a later episode plays: the best one holding it
	name     string
	overview string
	still    *models.Image
}

func (e localEpisode) source() string {
	if e.part > 0 {
		return localSource(e.file, e.part)
	}
	return e.group.Items[0].ID
}

func localSource(fileID string, part int) string {
	if part == 0 {
		return fileID
	}
	return fileID + "#" + strconv.Itoa(part)
}

// localPart splits a local source into its file and later episode.
func localPart(source string) (fileID string, part int) {
	fileID, n, ok := strings.Cut(source, "#")
	if !ok {
		return source, 0
	}
	part, _ = strconv.Atoi(n)
	return fileID, part
}

// localSeasonEpisodes lists a season's entries, in order; apart lists a file
// that holds several episodes once per episode the season has no file of its
// own for, each episode once.
func localSeasonEpisodes(season models.LocalMediaSeasonGroup, apart bool) []localEpisode {
	listed := map[int]bool{}
	for _, ep := range season.Episodes {
		listed[ep.EpisodeNumber] = listed[ep.EpisodeNumber] || len(ep.Items) > 0
	}
	var out []localEpisode
	for _, ep := range season.Episodes {
		if len(ep.Items) == 0 {
			continue
		}
		e := localEpisode{group: ep, number: ep.EpisodeNumber, name: ep.EpisodeTitle, overview: ep.EpisodeOverview, still: ep.EpisodeImage}
		end := ep.EpisodeNumber
		for _, f := range ep.Items { // a file of several episodes may be any version
			end = max(end, f.EpisodeNumberEnd)
		}
		if !apart && end > ep.EpisodeNumber {
			e.end = end
		}
		out = append(out, e)
		for n := ep.EpisodeNumber + 1; apart && n <= end; n++ {
			if listed[n] {
				continue
			}
			listed[n] = true
			later := localEpisode{group: ep, number: n, part: n}
			for _, f := range ep.Items {
				if f.EpisodeNumberEnd < n {
					continue
				}
				later.file = f.ID
				for _, info := range f.LaterEpisodes {
					if info.EpisodeNumber == n {
						later.name, later.overview, later.still = info.EpisodeTitle, info.EpisodeOverview, info.EpisodeImage
					}
				}
				break
			}
			out = append(out, later)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].number < out[j].number })
	return out
}

// localMovieItem builds a Movie from a movie-library group. The first file is
// the item, further ones are its versions (localVersions).
func (s *Server) localMovieItem(u *userState, libraryID string, g models.LocalMediaItemGroup) (dto.BaseItemDto, bool) {
	if len(g.Items) == 0 {
		return dto.BaseItemDto{}, false
	}
	file := g.Items[0]
	t := localTitle(g, &file, "movie")
	t.ID = firstNonEmpty(file.MatchedTitleID, "localmedia:"+file.ID)
	t.Name = firstNonEmpty(g.Title, file.DetectedTitle, file.FileName)
	ctx := t.context()
	ctx.Extra = libraryID
	id := s.ids.putTrusted(refLocal, file.ID, ctx)
	item := s.titleItem(u, t)
	// titleItem registered the catalog identity; point this item at the file.
	item.ID = id
	s.storedImageFields(&item)
	if item.UserData != nil {
		item.UserData.ItemID = id
	}
	if runtime := localRuntime(file); runtime != nil {
		item.RunTimeTicks = runtime
	}
	item.Container = strings.TrimPrefix(strings.ToLower(fileExt(file.FileName)), ".")
	return item, true
}

// localFiles returns the files a local movie or episode has: the item's own
// first. A later episode of a file has the files that hold it.
func (s *Server) localFiles(ctx context.Context, p *principal, ref itemRef) []models.LocalMediaItem {
	fileID, part := localPart(ref.Source)
	for _, g := range s.localLibraryGroups(ctx, p, ref.Ctx.Extra) {
		if ref.Ctx.ViewKey == "" {
			if len(g.Items) > 0 && g.Items[0].ID == fileID {
				return g.Items
			}
			continue
		}
		if g.ID != ref.Ctx.ViewKey {
			continue
		}
		for _, season := range g.Seasons {
			for _, ep := range season.Episodes {
				if part == 0 {
					if len(ep.Items) > 0 && ep.Items[0].ID == fileID {
						return ep.Items
					}
					continue
				}
				var holding []models.LocalMediaItem
				found := false
				for _, f := range ep.Items {
					if f.EpisodeNumberEnd >= part {
						holding = append(holding, f)
						found = found || f.ID == fileID
					}
				}
				if found {
					return holding
				}
			}
		}
	}
	return nil
}

// localVersions offers every file of a title that has several. As in
// Jellyfin, the first one's ID is the item's own.
func (s *Server) localVersions(ctx context.Context, p *principal, item *dto.BaseItemDto, ref itemRef) {
	files := s.localFiles(ctx, p, ref)
	if len(files) < 2 {
		return
	}
	_, part := localPart(ref.Source)
	var versions []dto.MediaSourceInfo
	s.releases.mu.Lock()
	defer s.releases.mu.Unlock()
	for i, f := range files {
		id := item.ID
		if i > 0 {
			id = deriveID(refLocal, localSource(f.ID, part))
			s.releases.addVersionLocked(id, item.ID)
		}
		v := versionStub(id, strings.TrimSuffix(f.FileName, fileExt(f.FileName)), localRuntime(f))
		v.Container = strings.TrimPrefix(strings.ToLower(fileExt(f.FileName)), ".")
		if f.SizeBytes > 0 {
			v.Size = int64Ptr(f.SizeBytes)
		}
		versions = append(versions, v)
	}
	item.MediaSources = versions
}

func fileExt(name string) string {
	if i := strings.LastIndex(name, "."); i >= 0 {
		return name[i:]
	}
	return ""
}

func (s *Server) localSeriesInfo(g models.LocalMediaItemGroup) titleInfo {
	var file *models.LocalMediaItem
	for i := range g.Seasons {
		for j := range g.Seasons[i].Episodes {
			if items := g.Seasons[i].Episodes[j].Items; file == nil && len(items) > 0 {
				file = &items[0]
			}
		}
	}
	t := localTitle(g, file, "series")
	t.ID = "localseries:" + g.ID
	return t
}

// localSeriesItem builds a Series for a show-library group.
func (s *Server) localSeriesItem(u *userState, libraryID string, g models.LocalMediaItemGroup, apart bool) dto.BaseItemDto {
	t := s.localSeriesInfo(g)
	ctx := t.context()
	ctx.Extra = libraryID
	ctx.ViewKey = g.ID
	id := s.ids.putTrusted(refLocalSeries, libraryID+"/"+g.ID, ctx)
	item := s.titleItem(u, t)
	item.ID = id
	s.storedImageFields(&item)
	item.DisplayPreferencesID = id
	item.ChildCount = intPtr(len(g.Seasons))
	total, unplayed := localEpisodeCounts(u, s.localSeriesRef(libraryID, g), g, -1, apart)
	item.RecursiveItemCount = intPtr(total)
	applyCounts(item.UserData, total, unplayed)
	if item.UserData != nil {
		item.UserData.ItemID = id
	}
	return item
}

func (s *Server) localSeriesRef(libraryID string, g models.LocalMediaItemGroup) seriesRef {
	t := s.localSeriesInfo(g)
	ctx := t.context()
	ctx.Extra = libraryID
	ctx.ViewKey = g.ID
	return seriesRef{Info: t, Src: libraryID + "/" + g.ID, GUID: s.ids.putTrusted(refLocalSeries, libraryID+"/"+g.ID, ctx)}
}

func (s *Server) localSeasonItems(u *userState, libraryID string, g models.LocalMediaItemGroup, apart bool) []dto.BaseItemDto {
	series := s.localSeriesRef(libraryID, g)
	var out []dto.BaseItemDto
	for _, season := range g.Seasons {
		ctx := series.Info.context()
		ctx.Extra = libraryID
		ctx.ViewKey = g.ID
		ctx.Season = season.SeasonNumber
		ctx.SeriesName = series.Info.Name
		ctx.SeriesPoster = series.Info.Poster
		id := s.ids.putTrusted(refLocalSeason, series.Src+"/s"+strconv.Itoa(season.SeasonNumber), ctx)
		item := s.seasonItem(u, series, models.SeriesSeason{Number: season.SeasonNumber, EpisodeCount: len(localSeasonEpisodes(season, apart))})
		item.ID = id
		s.storedImageFields(&item)
		item.DisplayPreferencesID = id
		total, unplayed := localEpisodeCounts(u, series, g, season.SeasonNumber, apart)
		item.RecursiveItemCount = intPtr(total)
		applyCounts(item.UserData, total, unplayed)
		out = append(out, item)
	}
	return out
}

func (s *Server) localEpisodeItems(u *userState, libraryID string, g models.LocalMediaItemGroup, seasonNumber int, apart bool) []dto.BaseItemDto {
	series := s.localSeriesRef(libraryID, g)
	// Direct episode requests must register the local season IDs they expose.
	s.localSeasonItems(nil, libraryID, g, apart)
	var out []dto.BaseItemDto
	for _, season := range g.Seasons {
		if seasonNumber >= 0 && season.SeasonNumber != seasonNumber {
			continue
		}
		seasonID := deriveID(refLocalSeason, series.Src+"/s"+strconv.Itoa(season.SeasonNumber))
		for _, ep := range localSeasonEpisodes(season, apart) {
			file := ep.group.Items[0]
			for _, f := range ep.group.Items {
				if ep.part > 0 && f.ID == ep.file {
					file = f
				}
			}
			info := episodeInfo{Season: season.SeasonNumber, Episode: ep.number, Name: ep.name, Overview: ep.overview}
			if ep.still != nil {
				info.Still = ep.still.URL
			}
			if file.Probe != nil && file.Probe.DurationSeconds > 0 {
				info.RuntimeMinutes = int(file.Probe.DurationSeconds / 60)
			}
			item := s.episodeItem(u, series, info)
			ctx := series.Info.context()
			ctx.Extra = libraryID
			ctx.ViewKey = g.ID
			ctx.Season, ctx.Episode, ctx.Name, ctx.Thumb = info.Season, info.Episode, info.Name, info.Still
			ctx.SeriesName = series.Info.Name
			ctx.SeriesPoster = series.Info.Poster
			id := s.ids.putTrusted(refLocal, ep.source(), ctx)
			item.ID = id
			if ref, ok := s.ids.get(id); ok {
				episodeImageFields(&item, ref)
			}
			if ep.end > 0 {
				item.IndexNumberEnd = intPtr(ep.end)
			}
			item.SeasonID = seasonID
			item.ParentID = seasonID
			if runtime := localRuntime(file); runtime != nil {
				item.RunTimeTicks = runtime
			}
			if item.UserData != nil {
				item.UserData.ItemID = id
			}
			out = append(out, item)
		}
	}
	return out
}

// localViewChildren lists a library's movies or shows.
func (s *Server) localViewChildren(ctx context.Context, p *principal, u *userState, libraryID string) []dto.BaseItemDto {
	var libType string
	for _, lib := range s.localLibraries(ctx, p) {
		if lib.ID == libraryID {
			libType = lib.Type
		}
	}
	if libType == "" {
		return nil
	}
	var out []dto.BaseItemDto
	for _, g := range s.localLibraryGroups(ctx, p, libraryID) {
		if libType == "show" {
			out = append(out, s.localSeriesItem(u, libraryID, g, p.onePerEpisode))
			continue
		}
		if item, ok := s.localMovieItem(u, libraryID, g); ok {
			out = append(out, item)
		}
	}
	return out
}

func localViewDefs(libs []localLibrary) []viewDef {
	defs := make([]viewDef, 0, len(libs))
	for _, lib := range libs {
		ct := dto.CollectionMovies
		if lib.Type == "show" {
			ct = dto.CollectionTVShows
		}
		defs = append(defs, viewDef{Key: localViewPrefix + lib.ID, Name: lib.Name, CollectionType: ct, Type: dto.KindCollectionFolder})
	}
	return defs
}

// localItemByRef rebuilds a local movie/episode/series/season item.
func (s *Server) localItemByRef(ctx context.Context, p *principal, u *userState, ref itemRef) (dto.BaseItemDto, bool) {
	libraryID := ref.Ctx.Extra
	switch ref.Kind {
	case refLocalSeries:
		if g, ok := s.findLocalGroup(ctx, p, libraryID, ref.Ctx.ViewKey); ok {
			return s.localSeriesItem(u, libraryID, g, p.onePerEpisode), true
		}
	case refLocalSeason:
		if g, ok := s.findLocalGroup(ctx, p, libraryID, ref.Ctx.ViewKey); ok {
			for _, item := range s.localSeasonItems(u, libraryID, g, p.onePerEpisode) {
				if item.IndexNumber != nil && *item.IndexNumber == ref.Ctx.Season {
					return item, true
				}
			}
		}
	case refLocal:
		_, part := localPart(ref.Source)
		groups := s.localLibraryGroups(ctx, p, libraryID)
		for _, g := range groups {
			if ref.Ctx.ViewKey != "" { // episode
				if g.ID != ref.Ctx.ViewKey {
					continue
				}
				for _, item := range s.localEpisodeItems(u, libraryID, g, ref.Ctx.Season, p.onePerEpisode || part > 0) {
					if item.ID == deriveID(refLocal, ref.Source) {
						return item, true
					}
				}
				continue
			}
			if len(g.Items) > 0 && g.Items[0].ID == ref.Source {
				return s.localMovieItem(u, libraryID, g)
			}
		}
	}
	return dto.BaseItemDto{}, false
}

// --- playback ----------------------------------------------------------------

type localPlaybackResponse struct {
	StreamPath      string  `json:"streamPath"`
	DurationSeconds float64 `json:"durationSeconds"`
	DisplayName     string  `json:"displayName"`
	FileName        string  `json:"fileName"`
}

func (s *Server) localPlaybackInfo(w http.ResponseWriter, r *http.Request, p *principal, itemID string, ref itemRef, req playbackInfoRequest) {
	// A version picked in the client is another file of the same title.
	fileID, part := localPart(ref.Source)
	sourceID := s.mediaSourceID(p.Profile.ID, p.Client.DeviceID, itemID)
	if want := normalizeID(req.MediaSourceID); want != "" && want != itemID && want != sourceID {
		for _, f := range s.localFiles(r.Context(), p, ref) {
			if deriveID(refLocal, localSource(f.ID, part)) == want {
				fileID, sourceID = f.ID, want
			}
		}
	}
	q := url.Values{"profileId": {p.Profile.ID}, "profileName": {p.Profile.Name}}
	var resp localPlaybackResponse
	callReq := internalRequest(r.Context(), p, http.MethodGet, "/api/library/items/"+url.PathEscape(fileID)+"/playback?"+q.Encode(), nil, map[string]string{"itemID": fileID})
	if _, err := callJSON(s.deps.Handlers.LocalItemPlayback, callReq, &resp); err != nil || resp.StreamPath == "" {
		writeJSON(w, http.StatusOK, dto.PlaybackInfoResponse{MediaSources: []dto.MediaSourceInfo{}, ErrorCode: "NoCompatibleStream"})
		return
	}
	status := &playback.PrequeueStatusResponse{
		Status:                playback.PrequeueStatusReady,
		StreamPath:            resp.StreamPath,
		DisplayName:           firstNonEmpty(resp.FileName, resp.DisplayName),
		Duration:              resp.DurationSeconds,
		SelectedAudioTrack:    -1,
		SelectedSubtitleTrack: -1,
	}
	sess := &playSession{
		ID:            randomHex(16),
		MediaSourceID: sourceID,
		ItemID:        itemID,
		ProfileID:     p.Profile.ID,
		DeviceID:      p.Client.DeviceID,
		Ref:           ref,
		owner:         p,
		status:        status,
		duration:      resp.DurationSeconds,
		hls:           map[string]string{},
		hlsFiles:      map[string]string{},
		hlsOwners:     map[string]bool{},
	}
	if probe := s.probeMedia(r.Context(), p, sess, status); probe != nil {
		s.selectLocalTracks(p, ref, status, probe)
		probe.fillStatus(status)
	}
	s.plays.add(sess)
	if !req.informational() {
		s.startThumbnails(p, sess, status)
	}
	source := s.vodMediaSource(r, p, sess, status, req)
	writeJSON(w, http.StatusOK, dto.PlaybackInfoResponse{MediaSources: []dto.MediaSourceInfo{source}, PlaySessionID: sess.ID})
}

// selectLocalTracks applies the profile's language preferences to a file.
func (s *Server) selectLocalTracks(p *principal, ref itemRef, status *playback.PrequeueStatusResponse, probe *mediaProbe) {
	if s.deps.SelectTracks == nil {
		return
	}
	var audio []models.AudioStreamInfo
	for _, a := range probe.AudioStreams {
		audio = append(audio, models.AudioStreamInfo{Index: a.Index, Codec: a.CodecName, Profile: a.Profile, Language: a.Language, Title: a.Title, Channels: a.Channels})
	}
	var subtitles []models.SubtitleStreamInfo
	for _, t := range probe.SubtitleStreams {
		subtitles = append(subtitles, models.SubtitleStreamInfo{Index: t.Index, Codec: t.CodecName, Language: t.Language, Title: t.Title, IsForced: t.Disposition["forced"] == 1, IsDefault: t.Disposition["default"] == 1})
	}
	selection := s.deps.SelectTracks(p.Profile.ID, "jellyfin-"+p.Client.DeviceID, ref.Ctx.TitleID, audio, subtitles)
	status.TrackSelection = selection
	status.SelectedAudioTrack, status.SelectedSubtitleTrack = selection.AudioStreamIndex(), selection.SubtitleStreamIndex()
}

// localEpisodeCounts counts a show's episodes and those not watched; season
// -1 means all.
func localEpisodeCounts(u *userState, series seriesRef, g models.LocalMediaItemGroup, season int, apart bool) (total, unplayed int) {
	for _, sn := range g.Seasons {
		if season >= 0 && sn.SeasonNumber != season {
			continue
		}
		for _, ep := range localSeasonEpisodes(sn, apart) {
			total++
			if u == nil || !u.episodePlayed("episode:"+episodeSource(series, sn.SeasonNumber, ep.number)) {
				unplayed++
			}
		}
	}
	return total, unplayed
}

// localProgressIdentity maps a local item to the catalog identity mediastorm
// tracks progress under, when the file was matched to metadata.
// localEpisodesAlsoHeld are the later episodes a local episode's file holds
// when it is listed once, numbered 5-6: watching it watches them too.
func (s *Server) localEpisodesAlsoHeld(ctx context.Context, p *principal, ref itemRef) []int {
	if ref.Kind != refLocal || ref.Ctx.ViewKey == "" || p.onePerEpisode {
		return nil
	}
	if _, part := localPart(ref.Source); part > 0 {
		return nil
	}
	end := ref.Ctx.Episode
	for _, f := range s.localFiles(ctx, p, ref) {
		end = max(end, f.EpisodeNumberEnd)
	}
	var out []int
	for n := ref.Ctx.Episode + 1; n <= end; n++ {
		out = append(out, n)
	}
	return out
}

func localProgressIdentity(ref itemRef) (mediaType, itemID string, ok bool) {
	titleID := ref.Ctx.TitleID
	if ref.Ctx.ViewKey != "" { // episode of a local show
		if len(ref.Ctx.ExternalIDs) == 0 {
			return "", "", false
		}
		series := titleInfo{MediaType: "series", ID: titleID, ExternalIDs: ref.Ctx.ExternalIDs}
		return "episode", strings.ToLower(fmt.Sprintf("%s:s%02de%02d", series.source(), ref.Ctx.Season, ref.Ctx.Episode)), true
	}
	// Unmatched files and Plex/Jellyfin library items carry a localmedia: ID;
	// the latter still have catalog external IDs to track progress under.
	id := titleInfo{MediaType: "movie", ID: titleID, ExternalIDs: ref.Ctx.ExternalIDs}.source()
	if strings.HasPrefix(id, "localmedia:") {
		return "", "", false
	}
	return "movie", id, true
}
