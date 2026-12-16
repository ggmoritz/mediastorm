package jellyfinbridge

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"novastream/internal/jellyfinbridge/dto"
	"novastream/models"
	"novastream/services/playback"
	"strings"
)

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
	s.addSubtitleFiles(r, p, sess, resp.StreamPath, &source)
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
