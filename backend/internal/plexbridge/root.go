package plexbridge

import (
	"net/http"
	"strings"

	"github.com/gorilla/mux"

	"novastream/internal/jellyfinbridge/dto"
)

// Who the server is and what it offers.

func (s *Server) handleIdentity(w http.ResponseWriter, r *http.Request) {
	reply(w, r, container().set("size", 0).set("apiVersion", "1.2.5").set("claimed", s.claimed()).set("machineIdentifier", s.machineID).set("version", Version))
}

// claimed reports whether the server belongs to a Plex account.
func (s *Server) claimed() bool { return false }

// features are the abilities reported to apps. Only what the bridge really
// does is listed, and never a Plex Pass the account does not have.
const features = "adaptive_bitrate,collections,home,livetv,server-manager,type-first"

// about writes the attributes shared by / and /media/providers.
func (s *Server) about(c *node) *node {
	signedIn := "none"
	if s.claimed() {
		signedIn = "ok"
	}
	return c.set("allowCameraUpload", false).set("allowChannelAccess", true).set("allowSharing", true).set("allowSync", false).set("allowTuners", true).
		set("apiVersion", "1.2.5").set("backgroundProcessing", true).set("certificate", s.claimed()).set("companionProxy", true).set("countryCode", "usa").
		set("diagnostics", "logs").set("eventStream", true).set("friendlyName", s.name()).set("hubSearch", true).set("itemClusters", true).
		set("livetv", 7).set("machineIdentifier", s.machineID).set("mediaProviders", true).set("multiuser", true).set("musicAnalysis", 0).
		set("myPlex", s.claimed()).set("myPlexMappingState", "unknown").set("myPlexSigninState", signedIn).set("myPlexSubscription", false).set("myPlexUsername", "").
		set("offlineTranscode", 0).set("ownerFeatures", features).set("platform", "Linux").set("platformVersion", "6.1").set("pluginHost", false).
		set("pushNotifications", false).set("readOnlyLibraries", true).set("streamingBrainABRVersion", 3).set("streamingBrainVersion", 2).set("sync", false).
		set("transcoderActiveVideoSessions", 0).set("transcoderAudio", true).set("transcoderLyrics", false).set("transcoderSubtitles", true).set("transcoderVideo", true).
		set("transcoderVideoBitrates", "64,96,208,320,720,1500,2000,3000,4000,8000,10000,12000,20000").
		set("transcoderVideoQualities", "0,1,2,3,4,5,6,7,8,9,10,11,12").
		set("transcoderVideoResolutions", "128,128,160,240,320,480,768,720,720,1080,1080,1080,1080").
		set("updatedAt", s.started.Unix()).set("updater", false).set("version", Version).set("voiceSearch", true)
}

func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	c := s.about(container())
	for _, d := range []string{"activities", "butler", "clients", "devices", "diagnostics", "hubs", "identity", "library", "livetv", "media", "playQueues", "playlists", "player", "resources", "search", "security", "servers", "statistics", "system", "transcode", "updater", "user", "video"} {
		c.add(el("Directory").set("count", 1).set("key", d).set("title", d))
	}
	reply(w, r, c)
}

func (s *Server) handleProviders(w http.ResponseWriter, r *http.Request) {
	content := el("Feature").set("key", "/library/sections").set("type", "content")
	content.add(el("Directory").set("hubKey", "/hubs").set("title", "Home"))
	pivot := func(id, key, kind, title, context, symbol string) *node {
		return el("Pivot").set("id", id).set("key", key).set("type", kind).set("title", title).set("context", context).set("symbol", symbol)
	}
	for _, sec := range s.sections(r) {
		full := s.sectionNode(sec)
		kind := "1"
		if sec.kind == "show" {
			kind = "2"
		}
		d := el("Directory")
		for _, a := range []string{"agent", "language", "refreshing", "scanner", "uuid"} {
			d.set(a, full.get(a))
		}
		d.set("id", text(sec.num)).set("key", sec.path()).set("hubKey", "/hubs/sections/"+text(sec.num)).set("type", sec.kind).set("title", sec.title).
			set("updatedAt", full.get("updatedAt")).set("scannedAt", full.get("scannedAt"))
		d.add(pivot("recommended", "/hubs/sections/"+text(sec.num), "hub", "Recommended", "content.discover", "star"),
			pivot("library", sec.path()+"/all?type="+kind, "list", "Library", "content.library", "library"))
		content.add(d)
	}
	content.add(el("Directory").set("id", "playlists").set("key", "/playlists").set("type", "playlist").set("title", "Playlists").
		add(pivot("playlists.video", "/playlists?playlistType=video", "list", "Video", "content.playlists.video", "playlist")))
	feature := func(kind, key string) *node { return el("Feature").opt("key", key).set("type", kind) }
	lib := el("MediaProvider").set("identifier", libraryID).set("title", "Library").set("types", "video").set("protocols", "stream").add(
		content,
		feature("search", "/hubs/search"), feature("match", "/library/matches"), feature("metadata", "/library/metadata"), feature("rate", "/:/rate"),
		feature("imagetranscoder", "/photo/:/transcode"), feature("promoted", "/hubs/promoted"), feature("continuewatching", "/hubs/continueWatching"),
		feature("actions", "/actions").add(el("Action").set("id", "removeFromContinueWatching").set("key", "/actions/removeFromContinueWatching")),
		feature("playlist", "/playlists").set("flavor", "universal"), feature("playqueue", "/playQueues").set("flavor", "universal"),
		feature("collection", "/library/collections"),
		el("Feature").set("scrobbleKey", "/:/scrobble").set("unscrobbleKey", "/:/unscrobble").set("key", "/:/timeline").set("type", "timeline"),
		feature("queryParser", ""), feature("universalsearch", "/library/search"),
	)
	c := s.about(container()).add(lib)
	for _, v := range s.views(r) {
		if v.CollectionType == dto.CollectionLiveTV {
			c.add(s.liveProvider())
		}
	}
	reply(w, r, c)
}

// liveProvider is added with live TV.
func (s *Server) liveProvider() *node { return nil }

// prefs are the server settings apps read.
func (s *Server) handlePrefs(w http.ResponseWriter, r *http.Request) {
	c := container()
	setting := func(id, label, kind, value, group string) {
		c.add(el("Setting").set("id", id).set("label", label).set("summary", "").set("type", kind).set("default", value).set("value", value).
			set("hidden", false).set("advanced", false).set("group", group))
	}
	setting("FriendlyName", "Friendly name", "text", s.name(), "general")
	setting("LibraryVideoPlayedThreshold", "Video played threshold", "int", "90", "library")
	setting("OnDeckWindow", "Weeks to consider for Continue Watching", "int", "16", "library")
	setting("allowMediaDeletion", "Allow media deletion", "bool", "false", "library")
	reply(w, r, c)
}

func empty(w http.ResponseWriter, r *http.Request) { reply(w, r, container()) }

func (s *Server) routes(r *mux.Router) {
	get := []string{http.MethodGet, http.MethodHead}
	h := func(path string, fn http.HandlerFunc, methods ...string) {
		r.HandleFunc(path, fn).Methods(methods...)
		if !strings.HasSuffix(path, "/") { // apps write some paths with a slash at the end
			r.HandleFunc(path+"/", fn).Methods(methods...)
		}
	}
	a := func(path string, fn http.HandlerFunc, methods ...string) { h(path, s.auth(fn), methods...) }

	h("/identity", s.handleIdentity, get...)
	r.HandleFunc("/", s.auth(s.handleRoot)).Methods(get...)
	a("/media/providers", s.handleProviders, get...)
	a("/:/prefs", s.handlePrefs, get...)
	for _, p := range []string{"/servers", "/clients", "/clients/profiles", "/system/agents", "/butler", "/updater/status", "/activities", "/statistics/media",
		"/statistics/bandwidth", "/devices", "/channels/all", "/player/proxy/poll", "/myplex/claim", "/library/matches", "/diagnostics", "/system"} {
		a(p, empty, get...)
	}
	a("/updater/check", empty, http.MethodPut) // the phone app asks after signing in

	a("/library", s.handleSections, get...)
	a("/library/sections", s.handleSections, get...)
	a("/library/sections/all", s.handleSections, get...)
	a("/library/sections/{section:[0-9]+}", s.handleSection, get...)
	a("/library/sections/{section:[0-9]+}/{list:all|unwatched|newest|recentlyAdded}", s.handleAll, get...)
	a("/library/sections/{section:[0-9]+}/composite/{version}", s.handleImage, get...)
	a("/library/sections/{section:[0-9]+}/{what}", s.handleValues, get...)
	a("/library/metadata/{ids:[0-9,]+}", s.handleMetadata, get...)
	a("/library/metadata/{id:[0-9]+}/{what:children|allLeaves|grandchildren}", s.handleChildren, get...)
	a("/library/metadata/{id:[0-9]+}/{what:similar|related}", s.handleRelated, get...)
	a("/library/metadata/{id:[0-9]+}/{what:extras|collections|reviews|posters|arts}", empty, get...)
	a("/library/metadata/{id:[0-9]+}/{what:thumb|art|squareArt|clearLogo|banner|poster}/{version}", s.handleImage, get...)
	a("/library/metadata/{id:[0-9]+}/{what:thumb|art|squareArt|clearLogo|banner|poster}", s.handleImage, get...)
	a("/library/recentlyAdded", s.handleRecentlyAdded, get...)
	a("/library/onDeck", s.handleContinue, get...)
	a("/library/search", s.handleLibrarySearch, get...)
	h("/:/resources/{file}", s.handleImage, get...)
	a("/photo/:/transcode", s.handlePhoto, get...)
	a("/service/ultrablur/colors", s.handleBlurColors, get...)

	a("/hubs", s.handleHubs, get...)
	a("/hubs/promoted", s.handleHubs, get...)
	a("/hubs/home", s.handleHubs, get...)
	a("/hubs/continueWatching", s.handleContinue, get...)
	a("/hubs/continueWatching/items", s.handleContinue, get...)
	a("/hubs/home/continueWatching", s.handleContinue, get...)
	a("/hubs/home/recentlyAdded", s.handleRecentlyAdded, get...)
	a("/hubs/search", s.handleHubSearch, get...)
	a("/hubs/sections/{section:[0-9]+}", s.handleSectionHubs, get...)
	a("/hubs/sections/{section:[0-9]+}/continueWatching/items", s.handleContinue, get...)
	a("/hubs/metadata/{id:[0-9]+}/related", s.handleRelated, get...)
	a("/hubs/metadata/{id:[0-9]+}/postplay", s.handleRelated, get...)
	a("/hubs/metadata/{id:[0-9]+}", s.handleRelated, get...)
}
