# Plex client requirements catalogue

What official Plex apps (and the common third-party ones) require from a Plex Media Server, or choke on. Each entry is a testable assertion. Purpose: input for the test tooling of our own Plex bridge in mediastorm.

**Source.** Knowledge mined from the public project *ether* (github.com/braedonsaunders/ether, GPL-3.0), which emulates a Plex Media Server: git history, release notes, code comments and test names in `internal/frontends/plex`, `internal/conform/plex`, `testdata/conform/plex`, `cmd/plexparity`, `docs/`. Everything here is described in our own words. No code and no fixtures are copied; do not copy them later either (licence).

**Reliability.** The statements are what ether's authors measured, reproduced or fixed. They are second-hand for us: nothing was re-tested against a real PMS or a real app while writing this. Rows marked "(inference)" are conclusions, not observations. Where ether deliberately differs from PMS this is noted.

## How to read the tables

- **Evidence**: 10-digit hex = ether commit. `fp:file.go:NN` = `internal/frontends/plex/file.go`, line NN (comment or test). `~docs/...` = document deleted from ether's tree, readable with `git show 0e63d5d7ef^:docs/<name>` (plex-api-notes, plex-client-behaviour, plextv-notes) or `git show 564c922f15^:docs/acceptance/<name>`. `#NNN` = ether GitHub issue. `*` in a fixture path stands for `web`, `ios`, `appletv`.
- **Severity**: blocks connect / blocks play / app crash / visible glitch / minor. "app crash" was added to the requested scale because two Roku findings terminate the app.
- **Test level**, the cheapest levels that can catch the bug:
  - *schema diff*: compare status, headers, element/field set, types, order against recordings of a real PMS
  - *scripted flow*: replay a client's request sequence (with its headers, omissions and timing) and assert on the answers
  - *Plex Web*: the real web app in an automated browser
  - *Android emulator*: the real Android app; good for UI, track picker and text subtitles, not for hardware decoders or HDMI audio
  - *AVPlayer (macOS)*: an AVFoundation player as judge for Apple HLS rules
  - *real device*: needed in addition when listed next to others, needed exclusively when alone

## Counts

| Group | Rows |
|---|---|
| CON (connection, identity, wire format) | 32 |
| AUT (auth) | 18 |
| LIB (library and browse) | 38 |
| MET (metadata detail) | 31 |
| HUB (hubs, home, search) | 28 |
| IMG (images) | 17 |
| PLY (playback decision, direct play, subtitles) | 64 |
| SES (sessions, timeline, notifications) | 31 |
| PQ (play queues) | 13 |
| LTV (Live TV/DVR) | 19 |
| DL (downloads) | 8 |
| SET (settings) | 6 |
| MSC (misc) | 8 |
| **Total** | **313** |

By severity: blocks connect 27, blocks play 90, app crash 2, visible glitch 147, minor 47. Rows for which only a real device can detect the bug: CON-06, HUB-10, HUB-11, PLY-22, PLY-23; a real device is listed among the levels in 62 rows.

## Which recordings exist (and which do not)

| Set | Content | Use |
|---|---|---|
| `testdata/conform/plex/web` | 62 responses (31 requests, each XML and JSON) of a real PMS 1.43.4, header profile Plex Web 4.160.0 / Chrome 129 / Windows | shape reference |
| `testdata/conform/plex/ios` | same 62, header profile Plex for iOS 8.40 / iOS 18 / iPhone | shape reference |
| `testdata/conform/plex/appletv` | same 62, header profile Plex for Apple TV 8.40 / tvOS 18 | shape reference |
| `testdata/conform/plex/decisions/corpus.json` | 18 decision requests: 3 profiles x XML/JSON x (legacy, MDE direct play, MDE without direct play) | decision codes |
| `internal/transcode/testdata/dash/pms-start.mpd` and init headers | one real PMS DASH manifest | DASH shape |

The 31 requests: `/`, `/identity`, `/library/sections`, a paged section listing, movie and show section prefs, movie detail with many include flags, show children, season children, episode detail, `/hubs`, `/hubs/promoted`, `/hubs/sections/{s}`, `/hubs/search` (empty and with results), `/hubs/continueWatching`, `/library/onDeck`, `/library/search`, `/media/providers`, a collection, a playlist, person by id and by tagKey with media, `/status/sessions`, `/myplex/account`, `/:/prefs`, three decisions.

**Important limits**

1. These are **not captures of the apps**. They are a recorder's probe requests carrying representative app headers; ether's corpus itself says the official clients' extra headers and query parameters are not captured, and the profile-extra is empty. They prove what PMS answers, not what apps ask.
2. Nothing is recorded for Android, Android TV, Fire TV, Roku, Samsung, LG, VIDAA, Xbox, PlayStation, HTPC/desktop, Infuse, Plezy, Plexamp. Knowledge about them comes from bug reports, server logs and a few sanitised request examples in tests (Roku search and MDE requests, Shield decision, Samsung profile, iOS Bedrock profile).
3. Not recorded: failed decisions, any POST/PUT/DELETE, HLS playlists, timelines, websocket streams, play queues, Live TV/DVR with a working tuner, downloads.
4. Listings are trimmed to 50 entries. Ids are replaced by placeholders.
5. `data-gaps.regexp` lists fields which ether's diff ignores: content-rating age, critic ratings, extras, chapter sources, theme, banner, view state, sort titles, deep-analysis and stream scanner details, Common Sense Media, labels, producers, similar, several provider and account fields. A green diff there says nothing about these fields.

**Consequence for our tooling:** we need our own recordings. Put a recording proxy between a real PMS and the real apps (Plex Web and Android emulator can be automated; iOS, Apple TV, Roku, Samsung, LG by hand once), and use these captures for schema diff and flow replay.

## Requirements

### CON: Connection, identity, discovery, wire format

| ID | Requirement (assertion) | Client(s) | Evidence | Severity | Test level |
|---|---|---|---|---|---|
| CON-01 | `GET /identity` answers 200 without any token and carries `machineIdentifier`, `version`, `claimed`, `apiVersion`, `size=0` | all | ~docs/plex-api-notes.md; fp:routes.go | blocks connect | schema diff |
| CON-02 | `machineIdentifier` on `/identity`, `/`, `/media/providers` and play-queue/playlist URIs is identical to the `clientIdentifier` of the server resource on plex.tv, and is stable across restarts | all | ~docs/plextv-notes.md; ~docs/plex-client-behaviour.md | blocks connect | scripted flow |
| CON-03 | The reported `version` is a real, current PMS build string (number-hash form); apps gate features on it. Pin the version that was verified by captures, do not track the newest | all, Roku notably | fp:server.go (DefaultPMSVersion); 86625ade87 | blocks connect | schema diff, real device |
| CON-04 | `GET /` returns the full server attribute set, and it is computed from the production wiring, not from empty defaults. `transcoderVideo`, `transcoderAudio`, `transcoderSubtitles` and friends must be true when the server can convert; otherwise Plex Web shows "server is not powerful enough" and never requests a decision | Plex Web | 020240f147; 71730eef25; fp:handlers_server.go:39 | blocks play | schema diff, Plex Web |
| CON-05 | `GET /` and `/media/providers` expose `myPlexSubscription` and `ownerFeatures` including the feature UUIDs; when missing, shared users get the Remote Watch Pass paywall | all remote/shared | 177b54c1cc; a0f0532e99 | blocks play | schema diff, real device |
| CON-06 | Remote playback by free users is refused client-side by plex.tv entitlements; no server response can lift that. The test account needs Plex Pass or a Remote Watch Pass for WAN tests | all official mobile/TV | ~docs/plex-client-behaviour.md | blocks play | real device |
| CON-07 | plex.tv registration publishes the server as product "Plex Media Server" providing "server", includes the port (missing port is rejected with 422) and then lists reachable `Connection` URIs; afterwards `resources` on plex.tv shows the server with those connections | all | ~docs/plextv-notes.md | blocks connect | scripted flow |
| CON-08 | Published connection list is refreshed when the LAN/WAN address changes and at least hourly | all | ~docs/plextv-notes.md | blocks connect | scripted flow |
| CON-09 | In Docker bridge networking the published LAN address is the host address, not the container address | all local | release-notes v0.3.13 | blocks connect | scripted flow |
| CON-10 | The plex.direct certificate is obtained via plex.tv and served by SNI; the chain validates and the name matches the dashed-IP host. Official apps reject untrusted certificates (inference from docs) | all, hard for iOS/tvOS/Roku/Web | ~docs/plextv-notes.md; ~docs/plex-client-behaviour.md | blocks connect | scripted flow, Plex Web, real device |
| CON-11 | With "secure connections required", the published URIs are https plex.direct ones; a plain http URI published in that mode leaves clients without a usable connection | all | release-notes v0.2.35 | blocks connect | scripted flow |
| CON-12 | Certificate requests back off after plex.tv answers 429 (lock-outs are long) | server side | ~docs/plextv-notes.md | blocks connect | scripted flow |
| CON-13 | Local discovery: the server replies by unicast to an M-SEARCH on UDP 32410, 32412, 32413, 32414 (multicast 239.0.0.250 and broadcast) with content type plex/media-server, resource identifier, name, port, update time and version | Fire TV, Android TV, others | ~docs/plextv-notes.md (section 9); internal/remote/gdm.go | blocks connect | scripted flow |
| CON-14 | GDM multicast membership is joined on every network interface; joining only the default one hides the server from TV apps on a second NIC | Fire TV, Android TV | a277f3f325; release-notes v0.2.56 | blocks connect | scripted flow |
| CON-15 | The server offers several working connections. Plex Web tests each with `/identity` and ranks direct over relay, loopback, private over public and, in the inspected bundle, plain HTTP over HTTPS; depending on build flags it drops HTTPS candidates altogether. Pages loaded over https need an https candidate (inference: browser mixed-content rule) | Plex Web | ~docs/plex-client-behaviour.md | blocks connect | Plex Web |
| CON-16 | Default representation is XML; JSON only when the Accept header prefers it. Media-range q values are honoured and a client that lists XML first with JSON later still gets XML | Roku, older TV, Android | e8b4a704d3; 43b87e47a6; fp:request.go:278 | blocks connect | schema diff |
| CON-17 | Content types are `text/xml;charset=utf-8` and `application/json`; every API answer has `X-Plex-Protocol: 1.0` and `Cache-Control: no-cache` | all | ~docs/plex-api-notes.md | blocks connect | schema diff |
| CON-18 | Compressed answers (gzip) keep the uncompressed size in `X-Plex-Content-Original-Length` and decode to exactly the same body | all | ~docs/plex-api-notes.md; fp:middleware.go:441 | minor | schema diff |
| CON-19 | Every `X-Plex-*` value is accepted as header or as query parameter, in any mix; the header wins over the query; lower-cased query names are accepted | Samsung, Roku, Android, Plezy | fp:request.go:149; fp:request_test.go:10 | blocks play | scripted flow |
| CON-20 | CORS headers appear only when the request has an `Origin`; the origin is echoed | Plex Web, Desktop, HTML TV apps | fp:middleware.go:63 | blocks connect | scripted flow, Plex Web |
| CON-21 | A real preflight (Origin plus requested method) gets 200 and lists the requested headers and methods on every route, including PUT/POST subtitle routes. A bare OPTIONS on those routes gives 404 on PMS | Plex Web, Desktop | 014fca43c7; fp:middleware.go:71 | visible glitch | scripted flow, Plex Web |
| CON-22 | Unknown paths answer 404 with a small HTML page, never an empty 200 container | all | 395b8d4576; c61cda12db | minor | schema diff |
| CON-23 | `/media/providers` lists the library provider with features content, search, match, metadata, rate, imagetranscoder, promoted, continuewatching, actions, playlist, playqueue, collection, timeline, queryparser, universalsearch; each feature key is a working route | all; modern apps build their whole navigation from it | ~docs/plex-api-notes.md; testdata/conform/plex/*/ (media_providers) | blocks connect | schema diff, scripted flow |
| CON-24 | The content feature holds Home, each library (with `id` and Pivot children) and Playlists | all current apps | fp:handlers_server.go; d3749ee3f6 | blocks connect | schema diff |
| CON-25 | Library directories omit `Pivot` and `id` only for Roku apps older than 6.4.2. The version compare reads only the numeric parts, so four-part or suffixed versions count as new; misparsing gives "Currently Unavailable" libraries | Roku | d3749ee3f6; fp:legacy_roku_test.go:5 | blocks connect | schema diff, real device |
| CON-26 | `/media/providers?includePreferences=1` repeats each library's `/prefs` settings inside the library Directory; without it the Roku app crashes when a library is opened | Roku | 37abd5411e; fp:issue652_roku_providers_test.go | app crash | schema diff, real device |
| CON-27 | LAN/remote is decided from the source IP behind trusted proxies; a client's `location=` parameter never changes it in either direction | all | abeb594e3a; fp:locality_test.go | visible glitch | scripted flow |
| CON-28 | Forwarded headers are used only from trusted proxies and spoofed hops ahead of the real one are ignored | reverse proxy setups | fp:trusted_proxy_test.go | minor | scripted flow |
| CON-29 | Libraries are published to the plex.tv sharing directory so that sharing and friends' library lists work | shared users | e6d8b8df26; release-notes v0.2.14 | blocks connect | scripted flow |
| CON-30 | `/myplex/account` has the root element `MyPlex` (not MediaContainer) and includes mapping state and mapping error attributes | Plex Web | testdata/conform/plex/*/ (myplex_account); ~docs/plex-api-notes.md | minor | schema diff |
| CON-31 | `/servers`, `/clients`, `/clients/profiles`, `/system/agents`, `/butler`, `/updater/status` return well-formed (possibly empty) containers rather than errors | Plex Web, tools | fp:routes.go; fp:client_profiles.go | minor | schema diff |
| CON-32 | The server does not answer 5xx during start-up with a body a client caches as "empty"; a not-yet-ready catalogue leads to a retryable answer | all | fp:handlers_metadata.go:129 | visible glitch | scripted flow |

### AUT: Authentication and authorisation

| ID | Requirement (assertion) | Client(s) | Evidence | Severity | Test level |
|---|---|---|---|---|---|
| AUT-01 | Every route except `/identity` (and static resources) needs a token and otherwise answers 401 with PMS's HTML body | all | ~docs/plex-api-notes.md; fp:middleware.go:203 | blocks connect | schema diff |
| AUT-02 | A temporary failure to validate a token (plex.tv down, database error) gives 503, never 401; 401 makes apps sign the server out | all | ~docs/plex-api-notes.md | blocks connect | scripted flow |
| AUT-03 | Known tokens keep working while plex.tv is unreachable (Ether: 24 h) | all | ~docs/plextv-notes.md | blocks connect | scripted flow |
| AUT-04 | Accepted tokens: the owner's account token, the per-server access token from plex.tv resources, friends' access tokens, Home/managed users' tokens, and delegation tokens | all | ~docs/plextv-notes.md; fp:accounts.go:90 | blocks connect | scripted flow |
| AUT-05 | Managed Home users without username or e-mail get a display name (their title) and can sign in | Home users | ~docs/plextv-notes.md | blocks connect | scripted flow |
| AUT-06 | `GET /security/token` (delegation) and `/security/resources` work for owner and shared users; casting and Samsung remote flows use them | Samsung, Cast, Companion | fp:samsung_part_token_test.go:129; fp:routes.go | blocks play | scripted flow, real device |
| AUT-07 | No URL written by the server into metadata, decisions, HLS or DASH contains the account token | all | 2985a3a4a1; 9b8fa7546d; fp:media_url_token_test.go | minor | schema diff, scripted flow |
| AUT-08 | Segments, init files, child playlists and subtitle renditions are fetchable using only what is in their own URL (no X-Plex headers, no token header), for every ladder rung | AVPlayer, ExoPlayer, dash.js, Roku, Samsung | fff90ac222; 0145c0d7c4; fp:ladder_test.go:72; fp:server_test.go:788 | blocks play | scripted flow |
| AUT-09 | `start.mpd` can be requested a second time from the same IP with only `?session=` and no credentials shortly after the authenticated request | Samsung Tizen (native DASH player) | 700cd66042; fp:dash_manifest_refetch_test.go | blocks play | scripted flow, real device |
| AUT-10 | The same credential-less refetch works for Live TV `start.m3u8`, and keeps working for as long as the channel is watched | Samsung Tizen | 2399fc1f8a; a91a834eaa; fp:live_manifest_refetch_test.go | blocks play | scripted flow, real device |
| AUT-11 | The credential-less refetch is read-only: other IP, other session, or never-started session give 401 | security | fp:stream_auth.go:262 | minor | scripted flow |
| AUT-12 | `/library/parts/...` with only `?X-Plex-Token=` and no client headers is served with ranges, and all those reads count as one session | Samsung AVPlay, libmpv players | bc7b680bd6; a53424fcb8; 9fef0682be; fp:samsung_part_token_test.go | blocks play | scripted flow |
| AUT-13 | A headerless part read inherits the capabilities of the same viewer's recent control request and not those of another device on that IP | Plezy, Samsung | fp:native_device.go:228; fp:plezy_caps_test.go:303 | blocks play | scripted flow |
| AUT-14 | The owner is account id 1 everywhere (`/accounts`, sessions, history, statistics, notifications); other Plex users use their plex.tv id | Tautulli, Tracearr, Plex Web dashboard | 87a0f21660; fp:accounts.go:16 | visible glitch | schema diff |
| AUT-15 | Owner-only routes (server prefs writes, accounts, butler, updater, terminate, devices) give 403 to others, not 401 | shared users | ~docs/plex-api-notes.md | minor | scripted flow |
| AUT-16 | Shared users see only shared libraries, and share filters (labels, ratings) apply to browse, search, hubs, collections, queues and direct keys alike | shared users | e26f1b9a8f; fp:share_browse_test.go | visible glitch | scripted flow |
| AUT-17 | `allowSync` on the server and on items mirrors the viewer's download permission | Plex Web, desktop, mobile | fp:handlers_server.go:28; 8b4908813c | visible glitch | schema diff |
| AUT-18 | A viewer's stream limit counts synthetic (headerless) players too | all | fp:samsung_part_token_test.go:269 | minor | scripted flow |

### LIB: Library sections and browse

| ID | Requirement (assertion) | Client(s) | Evidence | Severity | Test level |
|---|---|---|---|---|---|
| LIB-01 | MediaContainer attributes come as size, totalSize, offset first and the rest alphabetically; XML attribute order per element matches PMS | strict native parsers (no proven crash from order alone; inference) | ~docs/plex-api-notes.md; fp:conform_test.go:438 | minor | schema diff |
| LIB-02 | XML children use `Video`, `Directory`, `Playlist`, `Photo`/`Track` by type; in JSON the same rows are in `Metadata` or `Directory` | all | ~docs/plex-api-notes.md | blocks connect | schema diff |
| LIB-03 | JSON lists are arrays even with a single element (Metadata, Media, Part, Stream, Directory, Hub); the documented exceptions (for example `OnDeck.Metadata`) are single objects | Plex Web, iOS/Android native decoders | 901f002885; 297235512d | blocks connect | schema diff |
| LIB-04 | JSON scalar types match PMS per field: mixed bool/0-1/int/string quirks such as `Media.optimizedForStreaming` (int) versus `Part.optimizedForStreaming` (bool), collection `smart` as string, season-children `grandparentRatingKey` as int, decision ids as strings | iOS, Apple TV, Android strict decoders | ~docs/plex-api-notes.md; fp:handlers_metadata.go:1665; fp:convert.go:1252 | visible glitch | schema diff |
| LIB-05 | Numeric ids are positive integers that survive JavaScript number precision, below 2^53 (inference from the id blocks ether chose for version parts) | Plex Web, HTML TV apps | fp:subtitles_test.go:900; fp:play_identity.go | blocks play | schema diff |
| LIB-06 | `X-Plex-Container-Start`/`-Size` work as header or query, and answers carry `offset`, `size`, `totalSize` and the matching response headers | all | ~docs/plex-api-notes.md; testdata/conform/plex/*/ (sections all) | blocks connect | schema diff |
| LIB-07 | `X-Plex-Container-Size=0` returns no rows but the real `totalSize` | all, Tracearr | 3e9dc22ee4; fp:air_added_routes_test.go:189 | visible glitch | scripted flow |
| LIB-08 | Paging grammar equals PMS: a window needs both values; size is validated whenever present, start only together with size; signed 32-bit overflow is handled | all | 484e509aaf; fp:paging_grammar_test.go | minor | schema diff |
| LIB-09 | Walking any list page by page yields each item exactly once with a constant total. Applies to section lists, `/library/metadata/{id,id,...}`, children, collections, playlists items, hub items, similar/related, history, people media | Plex Web, PM4K, Tracearr, Apple TV | 0d435a3675; 6da0e9d702; 9ae3228be5; 78facb2862; 37ce4ebddb; 381bf99107 | visible glitch | scripted flow |
| LIB-10 | A missing title (unavailable, filtered) does not shorten a page in the middle of a listing | Apple TV grids, all | fp:handlers_metadata.go:2043 | visible glitch | scripted flow |
| LIB-11 | `excludeFields` is honoured on every library response; `excludeElements` only for PMS's allow-list, unknown names are ignored | LG, all | e14c044c3f; fp:response_shaping.go:12 | visible glitch | schema diff |
| LIB-12 | With Part excluded each Media keeps `partCount`; with Media excluded the item keeps `mediaCount` | LG and other HTML TV apps | 02994c62fb; fp:response_shaping.go:12 | blocks play | schema diff |
| LIB-13 | `/children` and `/allLeaves` ignore request options they do not know (for example `libraryHubsOnly`, async/check/skip/include flags) and never answer 4xx/5xx for them | Fire TV / Android TV 10.x, all | d7b22d000a; d6eb8ae7c6; d912b96f9f; docs/research/0312-firetv-search-468/findings.md | visible glitch | scripted flow |
| LIB-14 | Show children start with the "All episodes" Directory unless `excludeAllLeaves=1`; then seasons come first | all | docs/research/0312-firetv-search-468/findings.md; testdata/conform/plex/*/ (show children) | visible glitch | schema diff |
| LIB-15 | No row ever names parent or grandparent key 0; apps then request `/library/metadata/0` | iOS, Windows, Plex Web | 4198d73e28 | visible glitch | schema diff |
| LIB-16 | Season children on a cold first open are complete, or the request fails retryably. A partial list is cached by apps as the final one | Apple TV, Android | fe908091d2; 015837cc00; fp:handlers_metadata.go:129 | visible glitch | scripted flow |
| LIB-17 | Season ids are unique across shows and specials are listed as season 0 in stable order | all | release-notes v0.3.34 | visible glitch | scripted flow |
| LIB-18 | `/children` of a movie or episode is answered as PMS does (refusal), not with the item itself | all | a26ad5a2c8 | minor | schema diff |
| LIB-19 | `leafCount`, `viewedLeafCount`, `childCount` are identical between list, hub, search and detail rows, and `viewedLeafCount` is never sent without `leafCount`; clients treat that as fully watched | Plex Web, desktop, TV | 1d649533a2; b2be7d93de; 3db5d0073e; fp:poster_counts.go:34 | visible glitch | schema diff |
| LIB-20 | `/firstCharacter` buckets: one `#` bucket, counts and order equal to the actual titleSort listing under the same filters; a mismatch shifts the jump bar | Apple TV, iOS, Android | 8be9edea99; 18b8659816; 11a602c52f; fp:jumpbar_test.go:239 | visible glitch | scripted flow |
| LIB-21 | `includeMeta=1` adds the Meta block (Type, Filter, Sort, FieldType) nested in the list, while `/library/sections/{id}?includeDetails=1` has Type/FieldType at the root | Plex Web | cc8dba318f; fp:section_details_test.go | visible glitch | schema diff, Plex Web |
| LIB-22 | `/library/sections/{id}/query/parse` returns the parsed query tree for the current view; otherwise Advanced Filters spins forever | Plex Web | 90cb6c2f1a; fp:query_parse.go:10 | visible glitch | schema diff, Plex Web |
| LIB-23 | Filter operators work as on PMS: equals, not equals, strict and loose comparisons, relative dates, push/or/pop groups, unwatched, inProgress, resolution, hdr, multiple decades | Plex Web, all filter UIs | bd55103ff5; 4a675c304b; 38021a39c9 | visible glitch | scripted flow |
| LIB-24 | `guid=` gives the exact match or an empty list, never the unfiltered library | Discover / More Ways to Watch, tools | 6d07a4abc0; ad2cd3c503; fp:metadata_guid_list_test.go:50 | visible glitch | scripted flow |
| LIB-25 | Every library type including custom ones honours `sort` and filters; an unknown sort key is refused as on PMS | all | ef81717da8; c54e1c8b87 | visible glitch | scripted flow |
| LIB-26 | `type=` at section level lists shows (2), seasons (3), episodes (4), collections (18), tracks (10) accordingly | Plex Web, Tautulli, TV | 06cee993a8; 381bf99107 | visible glitch | scripted flow |
| LIB-27 | Listing rows omit `librarySectionID/Key/Title` (container has them); hub rows include them; `/library/search` rows have only the title | all | f20a1114a2; ~docs/plex-api-notes.md | minor | schema diff |
| LIB-28 | Trailing slashes and the aliases `/library/`, `/library/sections/{id}/`, `/library/sections/all` are accepted | PM4K | ab62e402b7 | visible glitch | scripted flow |
| LIB-29 | `/library/sections/{id}/prefs` types `default` and `value` as strings (in contrast to `/:/prefs`) | all | fp:handlers_library.go:116 | minor | schema diff |
| LIB-30 | Facet directories (genre, year, decade, contentRating, country, studio, resolution, collection, label) exist and unknown or unsupported ones are empty, not errors | all | fp:handlers_library.go:1994 | minor | scripted flow |
| LIB-31 | `/library/people/{id}` accepts both numeric tag id and 24-hex tagKey, and `/media` lists titles in titleSort order | Plex Web, Apple TV | 12b46af971; fp:handlers_people.go:19 | visible glitch | schema diff |
| LIB-32 | Playlists: list filters (`playlistType`, `sectionID`, smart), item paging, stable `playlistItemID`, duplicate items allowed, duration as sum of whole-second members, DELETE answers 204 | all, Plexamp, PM4K | 7702f6bc4b; 9ae3228be5; fp:handlers_playlists.go:638 | visible glitch | scripted flow |
| LIB-33 | Playlist mutation calls answer with the updated container; repeated titles keep their position | all | fp:handlers_playlists.go:1119 | visible glitch | scripted flow |
| LIB-34 | Audio playlists and music libraries follow artist/album/track types (8/9/10) and tracks carry playable Parts | Plexamp, all | a98e4c9274; fp:kind_presentation_test.go | blocks play | scripted flow |
| LIB-35 | Collections: `/library/collections/{id}` with `/children` and `/items`, `childCount` omitted when empty, order respected even when the app asks alphabetical | all | fp:handlers_metadata.go:1657; release-notes v0.4.1 | visible glitch | scripted flow |
| LIB-36 | A request cancelled by the client is never logged or cached as 404 | all | 42bcf5f217 | minor | scripted flow |
| LIB-37 | Refresh or scan requests do not announce activities which never end | Plex Web | fp:activities.go:195 | visible glitch | scripted flow |
| LIB-38 | Section detail has Location, agent, scanner, language, uuid, updatedAt and scannedAt; `updatedAt` changes invalidate client caches (inference) | all | testdata/conform/plex/*/ (library_sections) | minor | schema diff |

### MET: Metadata detail

| ID | Requirement (assertion) | Client(s) | Evidence | Severity | Test level |
|---|---|---|---|---|---|
| MET-01 | `/library/metadata/{key}` accepts numeric keys, comma-separated key lists, and plex:// guids with slashes in the path; unknown entries in a list are skipped | Infuse Watchlist, Discover | 568133e68f; fp:metadata_guid_list_test.go:17; fp:handlers_metadata.go:66 | visible glitch | scripted flow |
| MET-02 | With `checkFiles=1` each Part carries `exists` and `accessible`; without it they are omitted. Apple TV shows "Unavailable Media" and never sends a decision when they are missing | Apple TV | 2c73e3f206 | blocks play | schema diff, real device |
| MET-03 | `accessible=0` is sent only on definitive evidence, since apps remove the Play button | all | 24ca7075a1; fp:file_availability_test.go:136 | blocks play | scripted flow |
| MET-04 | Batched `checkFiles` on 100 keys returns fast and has no side effects | Tracearr | 2d2efc5a82 | minor | scripted flow |
| MET-05 | Every Media on a detail page has resolution, codecs and at least one Part with a video Stream. Without them HTML TV apps say "Unable to find setting item: MediaVersion" and never request a decision | LG, Samsung, VIDAA, Vizio | cc2a3fbba6; a14267e97b; 35b8c5ada5; aed25814f5; 95d07ed14f; fp:tv_app_version_facts_test.go | blocks play | schema diff, real device |
| MET-06 | Plex Web also needs a video Stream on the Part it plays; otherwise the settings panel throws and playback ends | Plex Web | fade58dd64; fp:variants.go:299 | blocks play | schema diff, Plex Web |
| MET-07 | Within a session the Media list keeps its length, order and ids (Media, Part, Stream) across detail re-reads, decisions, `/status/sessions` and subtitle downloads; apps hold a `mediaIndex` | Plex Web, Mac, Android, HTML TV | f9d38045c7; 6bb78a0870; fp:play_identity.go:3; fp:version_flow_test.go:330 | blocks play | scripted flow, Plex Web |
| MET-08 | Apps ignore `Media@selected` and choose by resolution, codec and bitrate; list entries must not advertise facts that make an app pick a version you do not want played | all official | be30974341; fp:version_slots.go:227 | visible glitch | scripted flow, real device |
| MET-09 | Audio and subtitle tracks are complete in the first detail or play-queue response. Mobile, TV and desktop players build the picker from it and do not re-read after start | Android, iOS, LG, Samsung, desktop | eb0a89c8c2; fp:bedrock_first_play_test.go:53; fp:lg_playback_test.go:285 | visible glitch | scripted flow, Android emulator, real device |
| MET-10 | Exactly one audio Stream is `selected` and the selection equals what a decision without stream ids will use; `default` is consistent with it | Android, iOS | aeba7bbaf1; fp:convert.go:1213 | visible glitch | schema diff, scripted flow |
| MET-11 | Stream ids are unique even for duplicate tracks, and the same track keeps its id across re-probe | all | 2575475bf9 | visible glitch | scripted flow |
| MET-12 | External subtitles have a `key` (`/library/streams/{id}`), embedded ones do not; both have codec, language, languageCode, languageTag, displayTitle, extendedDisplayTitle | all | ~docs/plex-api-notes.md; fp:convert.go:1673 | visible glitch | schema diff |
| MET-13 | `includeExtras`, `includeRelated`, `includeOnDeck`, `includeChapters`, `includeMarkers`, `includeGuids`, `includeReviews`, `includeCollections` add exactly those children in PMS's order (Extras before Related) | all | testdata/conform/plex/*/ (metadata); ~docs/plex-api-notes.md | visible glitch | schema diff |
| MET-14 | `OnDeck` on a show contains a single episode object in JSON, not an array; otherwise the show's Play button posts an empty queue URI | Plex Web | 297235512d; fp:show_play_test.go:8 | blocks play | schema diff, Plex Web |
| MET-15 | The `Guid` child list and the `guid` attribute coexist in JSON without a case-insensitive key clash | Android/.NET-like decoders, tools | release-notes v0.2.48 | visible glitch | schema diff |
| MET-16 | Chapters have a 1-based index, start/end offsets and thumb; markers are in timeline order, and only the last credits marker has `final` | all | a8f6bbcc2b; fp:streams_features.go:298 | visible glitch | schema diff |
| MET-17 | Role/Director/Writer tags carry a `tagKey` only if it is a true 24-hex Plex person id. Plex Web sends any non-empty value to plex.tv discover and errors; native apps need a real one for the cast row | Plex Web; iOS/tvOS/Android | f64ede3d0d; 780d049dd6; fp:convert.go:824 | visible glitch | schema diff, Plex Web |
| MET-18 | `guid` (plex://) and `slug` are present only when the identity is verified; apps fetch cast, art and watch state by guid from Plex's cloud, so a wrong one shows another title | iOS, Android, TV, Plex Web | 7d870bbec8; 2ef5337cdd | visible glitch | schema diff, real device |
| MET-19 | Items carry the Image list (coverPoster, background, clearLogo, snapshot) and UltraBlurColors in both list and detail | current apps' hero design | 3df9039267; fp:convert.go:650 | visible glitch | schema diff |
| MET-20 | Season and episode rows carry parent*/grandparent* key, ratingKey, title, thumb, art, theme, guid and slug as PMS does | all | testdata/conform/plex/*/ (season children); fp:convert.go:429 | visible glitch | schema diff |
| MET-21 | When metadata changes while a page is open, a timeline notification with state 5 is sent for that ratingKey and without `metadataState`/`mediaState`; with "created" native pages do not reload | Apple TV, iOS, Android, Plex Web | 2e2ad5f0c8; fp:notify.go:537; fp:variants_test.go:895 | visible glitch | scripted flow, real device |
| MET-22 | `PUT /library/metadata/{id}/refresh` answers 200 with an empty body; 404 for unknown titles | Infuse, all | 5f92b7ed5d; fp:metadata_refresh.go:15 | minor | scripted flow |
| MET-23 | `/library/metadata/{id}/subscription/modes` answers; a 404 ends the download flow in the desktop app | Plex for Mac/Windows | 51b3380b15; fp:handlers_metadata.go:1454 | visible glitch | schema diff |
| MET-24 | `/library/metadata/{id}/tree` answers for "Get Info" | Plex Web | ~docs/plex-api-notes.md; fp:routes.go | minor | schema diff, Plex Web |
| MET-25 | `/library/metadata/{id}/extras` lists clips with subtype and numeric extra type; extras play via the same decision path | all | fp:handlers_extras.go:222 | visible glitch | scripted flow |
| MET-26 | `/hubs/metadata/{id}/postplay` and `/related`, `/similar` answer quickly even if empty and their hubKey names exactly the rendered items | all | fp:postplay_hubkey_characterization_test.go:16 | visible glitch | scripted flow |
| MET-27 | Detail requests stay responsive (under about 4 s cold) even when track probing is needed | Android | fp:handlers_metadata.go:949 | visible glitch | scripted flow |
| MET-28 | `editionTitle` is set for distinct cuts only | all | fp:variants.go:426 | minor | schema diff |
| MET-29 | Decision rows drop Image and Guid, while detail has both | all | fp:playback.go:1979 | minor | schema diff |
| MET-30 | Theme music: show `theme`, season `parentTheme`, episode `grandparentTheme` point to a playable audio route | all | fp:handlers_metadata.go:1257 | minor | scripted flow |
| MET-31 | Write routes used by apps exist for the owner: title edits, match, poster and art upload/select, `prefs`, delete; unsupported ones are refused clearly | Plex Web, mobile | fp:routes.go; release-notes v0.4.0 | minor | scripted flow |

### HUB: Hubs, home, search

| ID | Requirement (assertion) | Client(s) | Evidence | Severity | Test level |
|---|---|---|---|---|---|
| HUB-01 | Each Hub has hubIdentifier, key, hubKey, title, type, context, size, more, style, promoted, random with PMS types; identifiers are unique in one answer | all | testdata/conform/plex/*/ (hubs); ~docs/plex-api-notes.md | visible glitch | schema diff |
| HUB-02 | Every emitted hub `key` and `hubKey` is fetchable and returns the same items, paged and with a total equal to the hub's, also after a server restart | Plex Web, Windows, Apple TV, Infuse | f0d40df53e; ffe9091e25; fp:library_home_plexweb_test.go:70 | visible glitch | scripted flow |
| HUB-03 | A paged hub refresh always has `totalSize`; Plex Web reads a missing one as 0 and removes the row | Plex Web, desktop | fp:handlers_hubs.go:1298; fp:continue_watching_update_test.go:65 | visible glitch | scripted flow, Plex Web |
| HUB-04 | A hub key made of an id list is also pageable via `/library/metadata/a,b,c` | Plex Web | 0d435a3675; fp:metadata_list_paging_test.go:19 | visible glitch | scripted flow |
| HUB-05 | Home has exactly one Continue Watching hub with PMS's identifiers (`home.continue` style hero on `/hubs`, `continueWatching` on its own route) and no duplicates | all | 75a7998b0c; fp:hubs_dedupe_test.go | visible glitch | schema diff |
| HUB-06 | Empty hubs are dropped from Home (Android draws blank rows) | Android TV, mobile | d2ae79a65f | visible glitch | schema diff, Android emulator |
| HUB-07 | `/hubs/search` always returns PMS's full fixed hub list (17 hubs) including empty ones, also for no result | Roku (strict), all | b5e6074c3c; fp:handlers_hubs.go:1921 | visible glitch | schema diff, real device |
| HUB-08 | Per-library Home: native apps call `/hubs/promoted` once per pinned library (`contentDirectoryID`, `pinnedContentDirectoryID`); shared rows appear under exactly one of them, per-library rows under their own | iOS, Apple TV, Android, Roku | f55f048aba; 26f5cd1ced; 2eab08b512; fp:scoped_home_collections_test.go:31 | visible glitch | scripted flow, real device |
| HUB-09 | Plex Web uses the single-library form of the same route for "Recommended" and then refetches each hub key on mount; both uses must be told apart | Plex Web, Windows | d4e559393f; fp:home_sections.go:669 | visible glitch | scripted flow, Plex Web |
| HUB-10 | With no library pinned, TV apps do not ask the server for Home at all; nothing server-side fixes it | TV apps | release-notes v0.4.0 | visible glitch | real device |
| HUB-11 | TV apps move a hub whose identifier or key reads like "continue watching" to the top | Apple TV, Android TV | e444c0b157 | minor | real device |
| HUB-12 | The first Home row's items have `art`, else iOS shows a blank band | iOS | b1ad78851c | visible glitch | schema diff, real device |
| HUB-13 | `Meta.DisplayImage` with coverArt is not sent to Plex Web, desktop, HTPC or HTML TV apps: their normaliser drops it and the card has no image | Plex Web family | ace8dc4fcc; internal/clientreg/registry.json | visible glitch | schema diff, Plex Web |
| HUB-14 | Infuse only draws PMS row kinds (recently added, recent playlists, promoted collections `custom.collection.*`) and folds items of others into the next row | Infuse | 8fbadaed96; f5beb53ede; f78e740fb0 | visible glitch | scripted flow, real device |
| HUB-15 | Continue Watching is limited to 40 items and the age window and equals `/library/onDeck`; finished episode is replaced by the next one | all | 7ef282b536; ca79d11688 | visible glitch | scripted flow |
| HUB-16 | After finish, scrobble or removal, Continue Watching changes at once and a library timeline event tells clients to reload it | all | fp:notify.go:521; release-notes v0.2.5 | visible glitch | scripted flow, Plex Web |
| HUB-17 | `/actions/removeFromContinueWatching` removes the item and keeps watch history | all | fp:routes.go; fp:resume_shelves_test.go:119 | visible glitch | scripted flow |
| HUB-18 | Home answers within the client's time-out even cold (seconds, not tens); slow Home leads to retries that pile up | all | 623e3854a2 | visible glitch | scripted flow |
| HUB-19 | `/hubs/search` without a query gives 400 with the HTML body; limits are validated | all | d9eae935ec; ee8f6ee66b | minor | schema diff |
| HUB-20 | A search superseded by the next keystroke returns the normal empty shape, not 4xx/5xx | all, Roku | b88e5d7902; 6678842091 | visible glitch | scripted flow |
| HUB-21 | `searchTypes` is accepted repeated or comma-separated and case-insensitive (movies, tv, people, categories, music, livetv, otherVideos) | Apple TV, Roku | a60aaf82e3; fp:roku_search_contract_test.go | visible glitch | scripted flow |
| HUB-22 | `contentDirectoryID` with several ids and the word `playlists` is accepted in search | Roku | fp:playlist_search_test.go:36 | visible glitch | scripted flow |
| HUB-23 | `/library/search` answers with SearchResult entries with score and Metadata or Directory; iOS and Apple TV only draw Metadata | iOS, Apple TV, Android TV, Roku | dcba7e3c48; fp:livetv_search.go:34 | visible glitch | schema diff, real device |
| HUB-24 | No SearchResult with a `Channel` child is ever sent to Roku; the app exits to the Roku home screen | Roku | fd6e0ede6c; fp:livetv_search_roku_test.go | app crash | schema diff, real device |
| HUB-25 | Search rows carry verified guids so that "more ways to watch"/source merging works | Fire TV, Discover | release-notes v0.3.22 (#819); fp:metadata_guid_list_test.go:50 | visible glitch | scripted flow |
| HUB-26 | Relevance scores are within 0 and 1 and order results; strong title matches come before people | all | fp:handlers_hubs.go:2042 | minor | scripted flow |
| HUB-27 | `/hubs/continueWatching/items`, `/hubs/sections/{id}`, `/hubs/items`, `/hubs/home/*` accept paging and `count` | all | 37ce4ebddb; fp:routes.go | visible glitch | scripted flow |
| HUB-28 | Related hubs omit `librarySection*` and `promoted` as PMS does | all | ~docs/plex-api-notes.md | minor | schema diff |

### IMG: Images and photo transcoder

| ID | Requirement (assertion) | Client(s) | Evidence | Severity | Test level |
|---|---|---|---|---|---|
| IMG-01 | `/photo/:/transcode` accepts `url` as a path or as an absolute URL to this server under any of its names (LAN IP, plex.direct, public host, an earlier connection, explicit default port) and resolves it locally | Android, Plex Web, all | f81515db67; e50ae5e2c3; fp:images.go:728 | visible glitch | scripted flow, Android emulator |
| IMG-02 | Nested query parameters of the inner `url` survive (variants, stamps, sizes) | Apple TV | e4897b2187; fp:images.go:798 | visible glitch | scripted flow |
| IMG-03 | Width/height semantics incl. `minSize` and `upscale` are those of PMS and the result has the requested size; invalid or missing dimensions are refused before the URL is looked at | all | 51c84115c3; 9bed574033; 90233140e0 | visible glitch | schema diff, scripted flow |
| IMG-04 | `format=` decides the returned content type and bytes | Android | f81515db67; fp:android_images_test.go | visible glitch | scripted flow, Android emulator |
| IMG-05 | External hosts are refused in `url` (no open proxy) and credentials in the nested URL are ignored | security | fp:images.go:750 | minor | scripted flow |
| IMG-06 | Live TV logos, catch-up art, avatars and collection posters also work through the transcoder | all | fp:catchup.go:366; fp:collection_artwork_test.go:70; fp:account_avatar.go:105 | visible glitch | scripted flow |
| IMG-07 | `/library/metadata/{id}/thumb/{stamp}` without size parameters returns a sensible size, not a multi-MB original (took up to 8 s per image) | Plezy | 4419f0512d; fp:images.go:392 | visible glitch | scripted flow |
| IMG-08 | Image attributes are server paths with a stamp and no query string; the stamp changes when the image changes | all (local caches) | a42329d140; fp:collection_artwork.go:58 | visible glitch | schema diff |
| IMG-09 | No provider image path leaks raw as `thumb`/`art` of library items | all | d10dde7a8a | visible glitch | schema diff |
| IMG-10 | Image routes support HEAD, ETag/If-None-Match and private caching | all | fp:images.go:505; docs/plex-adapter/artwork.md | minor | scripted flow |
| IMG-11 | `/services/ultrablur/colors` and `/service/ultrablur/colors` answer with a palette, in XML and JSON | Apple TV | ecd752c5cc; fp:routes.go:173; fp:ultrablur_route_test.go:76 | visible glitch | schema diff |
| IMG-12 | Items without artwork get a generated image or no attribute, never a URL answering 404 | all | fp:convert.go:255 | visible glitch | scripted flow |
| IMG-13 | Seek previews: `indexes` on a Part exists only when `/library/parts/{id}/indexes/sd` delivers a valid BIF and `/sd/{offset ms}` a JPEG | Plex Web, Tautulli, all | fp:handlers_indexes.go:145; fp:tautulli_compat_test.go:519 | visible glitch | scripted flow |
| IMG-14 | Guide channel logos for the official Apple TV, iOS and Android apps are public HTTPS, token-free, non-SVG URLs, since these apps load them through Plex's cloud even on the LAN | Apple TV, iOS, Android | 33f51b73bb; 727bcfb4ac; 248fcd5fad; fp:livetv_logo_cloud.go:32 | visible glitch | schema diff, real device |
| IMG-15 | Guide logos for Plex Web are absolute URLs carrying their own authorisation | Plex Web | a52b5ec0d5; fp:livetv_api.go:400 | visible glitch | Plex Web |
| IMG-16 | Guide logos for third-party apps on the same platforms are normal server paths (product decides, not platform) | Plezy | b5055ec5f9; fp:livetv_logo_compat_test.go:509 | visible glitch | scripted flow |
| IMG-17 | Account avatars in `/accounts`, sessions and the Home switcher load standalone from the connected server | Plex Web | fp:account_avatar.go:28 | minor | Plex Web |

### PLY: Playback decision, direct play, streams, subtitles

| ID | Requirement (assertion) | Client(s) | Evidence | Severity | Test level |
|---|---|---|---|---|---|
| PLY-01 | A direct-play answer to `hasMDE=1` has `mdeDecisionCode=1000` plus the source Media/Part as direct play, and no general or transcode codes | Plex Web, iOS, Apple TV, Android, Roku | testdata/conform/plex/decisions/corpus.json; c6080ca89e; fp:playback.go:2015 | blocks play | schema diff |
| PLY-02 | The same request with `directPlay=0`, and legacy requests without MDE, carry general, directPlay and transcode decision codes and texts in PMS's ranges (1xxx ok, 2xxx general, 3xxx direct play, 4xxx transcode) | all | d9eae935ec; testdata/conform/plex/decisions/corpus.json; fp:playback.go:30 | blocks play | schema diff |
| PLY-03 | An unplayable title gives HTTP 200 with codes 2000/3000/4000 and a readable reason in every decision text, and no Media; not a 4xx/5xx | all | ~docs/acceptance/issue-315.md; fp:playback.go:1940 | blocks play | scripted flow, real device |
| PLY-04 | Decision answers within about 2 s, or an identical repeated request joins the running work; Plex Web aborts and retries | Plex Web | 2e7eedcd21 | blocks play | scripted flow, Plex Web |
| PLY-05 | Decision never exceeds about 30 s; Samsung was measured giving up at 30.5 s | Samsung, all | 3a7c510fa5; docs/acceptance/i483-samsung-dash.md | blocks play | scripted flow |
| PLY-06 | `X-Plex-Platform` values `iOS` and `tvOS` are accepted. Real PMS itself answers 400 to a decision with platform "iPhone" or "Apple TV", so test profiles must use the real values | test tooling | testdata/conform/plex/manifest.json | blocks play | schema diff |
| PLY-07 | A missing `mediaIndex` means automatic; -1 and malformed values fall back; an index out of range is refused; a Part id in the path wins over the index | all | 027e1c728a; fp:pms_decision_probe_test.go; fp:playback.go:684 | blocks play | scripted flow |
| PLY-08 | `X-Plex-Client-Profile-Extra` is parsed completely: several directives, add and append transcode targets, limitations with upper bound / match / list / replace, direct-play profiles | all | fp:caps.go; fp:caps_ios_hdr_test.go:26; ~docs/plex-api-notes.md | blocks play | scripted flow |
| PLY-09 | An append directive extends the named profile's target and does not replace it (Roku appends AV1 and stays H.264 capable) | Roku | release-notes v0.3.29; fp:mde_audio_target_test.go:90 | blocks play | scripted flow |
| PLY-10 | A resolution limitation applies only to its codec: an H.264 1080p limit does not cap 4K HEVC | Roku | 51402da3b9; fp:caps_test.go:214 | visible glitch | scripted flow |
| PLY-11 | Transcode-target or quality hints do not block direct play when the request allows it at original quality | Plezy | 708299e539; fp:plezy_caps_test.go:146 | visible glitch | scripted flow |
| PLY-12 | After the user lowers quality, a request with `hasMDE=1&directPlay=1` and a lower bitrate/resolution is not answered with direct play; the app would keep reading the original file | Plex for Mac | 95adc6c937; fp:playback.go:2030 | blocks play | scripted flow, real device |
| PLY-13 | Direct play and segmented output are judged separately: LG and VIDAA direct play HEVC files but take only H.264 in HLS | LG, VIDAA | 3bc9dae629; fp:caps.go:734 | blocks play | scripted flow, real device |
| PLY-14 | The browser gets HDR/10-bit HEVC only when the request affirms it (bit depth, PQ/HLG list); a deny list is recognised as a denial | Plex Web (Chrome, Safari, Firefox) | 4c81db9bc6; 6f15e9a904; de690ba33f | blocks play | Plex Web |
| PLY-15 | Desktop and HTPC apps are not given browser capabilities | Plex for Windows/Mac/Linux, HTPC | 1809c260f9; 9c5cfd5b6e | visible glitch | scripted flow |
| PLY-16 | The decision reflects the true source tracks: a browser that assumed AAC is not told "direct play" for an AC-3 track (silent playback) | Plex Web | 8313e57dbd; fp:enrich_test.go:593 | blocks play | scripted flow, Plex Web |
| PLY-17 | AAC in DASH is stereo when the profile leaves the channel count open | Plex Web, Samsung | 2b2c856c6b; fp:caps.go:786 | blocks play | Plex Web, real device |
| PLY-18 | Dolby audio is copied or produced for Roku only when the request declares it; otherwise stereo AAC, else silence | Roku | 9d0898f3e9; fp:mde_audio_target_test.go:68 | blocks play | scripted flow, real device |
| PLY-19 | Plex for Android phones never get E-AC-3/AC-3/DTS copied into segmented Matroska although they declare it; playback freezes after the first segment | Android Mobile | 1465765a42; fp:convert_surround_test.go:110 | blocks play | scripted flow, real device |
| PLY-20 | DTS goes into HLS for Android and Google TV only with established decoder/sink support; otherwise it is converted | Android TV, Google TV | fp:caps.go:105; release-notes v0.4.1 | blocks play | scripted flow, real device |
| PLY-21 | TrueHD is direct played only when the file decoders or passthrough are declared | Android TV, Shield | fp:caps.go:1076; fp:playback.go:2036 | blocks play | scripted flow, real device |
| PLY-22 | MP3 in Apple TV HLS is converted to AAC | Apple TV | internal/clientreg/registry.json | blocks play | real device |
| PLY-23 | Dolby Vision profile 7/8.1 in Matroska is sent to iOS/tvOS as its HDR10 base layer; as Dolby Vision it never renders | Apple TV, iOS | e10da4be9e; 681dde9b5e | blocks play | real device |
| PLY-24 | Dolby Vision profile 5 is copied only to capable clients and tone-mapped with RPU for all others | all | fp:device_profile.go:524; fp:device_profile_test.go:183 | blocks play | scripted flow, real device |
| PLY-25 | Devices without the stream's DV profile see the Media described as HDR10, else their own engine jumps to another version | Shield 2017 | fp:issue191_regression_test.go:54; fp:variants.go:362 | visible glitch | scripted flow, real device |
| PLY-26 | Quality and bitrate negotiated on the decision remain valid when start omits them | Samsung, native loaders | b922bb63de; fp:playback.go:875 | blocks play | scripted flow |
| PLY-27 | A start omitting `hasMDE`, profile, product, session or client headers continues the matching decision | Roku, ExoPlayer, AVPlayer | 165a79ae0b; fp:playback.go:559; fp:start_inherits_mde_test.go | blocks play | scripted flow |
| PLY-28 | A start without any decision works (implicit decision) | all | 44e7f39fd5; fp:session_decisions.go:32 | blocks play | scripted flow |
| PLY-29 | A start after a direct-play decision that now disallows direct play re-decides into a stream | all | fp:enrich_test.go:509; fp:playback.go:2713 | blocks play | scripted flow |
| PLY-30 | Failed starts end with 400/403/404, without HTML and without `Retry-After`; a 503 with retry advice makes media loaders loop | all, Fire TV | ~docs/acceptance/issue-315.md; fp:playback.go:164 | blocks play | scripted flow |
| PLY-31 | A busy encoder is reported as a retryable condition with a reason, not as "unsupported" | all | 149f8aa055 | blocks play | scripted flow |
| PLY-32 | A new decision clears the failure text of the previous title; Roku keeps one session identifier for the whole app run | Roku | 774d3ee404; fp:stale_termination_test.go:28 | blocks play | scripted flow |
| PLY-33 | Part URLs support GET and HEAD, ranges with 206/Content-Range/416, exact Content-Length and right MIME type; HEAD is not counted as a play | all | b2efce6896; ~docs/plex-api-notes.md | blocks play | scripted flow |
| PLY-34 | The part key from the metadata is usable during the whole session; the bare changestamp path without a file name is served too | PM4K, all | ec9f94e047; fp:routes.go:354 | blocks play | scripted flow |
| PLY-35 | Range reads of one playback always return bytes of the same file; when the source has changed a stale range is refused | all, downloads | fp:source_ended.go:24 | blocks play | scripted flow |
| PLY-36 | `download=1` on a part delivers the file for saving | Plex Web | d62ad2e9e5; fp:playback.go:4015 | visible glitch | Plex Web |
| PLY-37 | Android gets only the admitted Media in a direct-play decision | Android | 0f47e90bdd; fp:playback.go:2082 | visible glitch | scripted flow, Android emulator |
| PLY-38 | Android, Fire TV, LG, Samsung, Vizio, VIDAA, Xbox and PlayStation decisions list all audio and subtitle streams; Plex Web, iOS and Apple TV get only the selected ones | as listed | f0beab7ecc; 1e90199360; 108c8ab615; internal/clientreg/registry.json | visible glitch | schema diff, Android emulator |
| PLY-39 | Unselected streams in a decision have no `decision` or `location` and keep their source `index`; marking them makes dash.js request a representation which does not exist | Plex Web | 21df668d31; fp:handlers_dash.go:275 | blocks play | schema diff, Plex Web |
| PLY-40 | `PUT /library/parts/{id}` with audioStreamID / subtitleStreamID / allParts stores the choice: 0 is off, -1 is default; POST works too; the next metadata read shows the new selection | all; Apple TV menu checks it at once | 438b64b79a; 350ae8a294; fp:playback.go:4380 | visible glitch | scripted flow |
| PLY-41 | A client echoing a server-selected stream (timeline, decision) is not stored as a manual pick | all | 254ba9401e; fp:automatic_subtitles.go:23 | visible glitch | scripted flow |
| PLY-42 | Track change while playing (PUT, stop, new decision, start at offset) continues with the same file and position | all | fp:track_restart.go:11 | blocks play | scripted flow |
| PLY-43 | `subtitles=none` means "the player draws it": the selected track stays selected, marked ignore | Android, Apple TV | 693ff995c4; fp:playback.go:2302 | visible glitch | schema diff, Android emulator |
| PLY-44 | A burnt subtitle is reported as burn even when the request said `subtitles=none` | Android, Android TV | 8f52b47570; fp:issue191_android_subs_test.go:134 | visible glitch | schema diff, real device |
| PLY-45 | The selected subtitle in Android Matroska segments keeps an `index`; a missing one is read as "disabled" | Android | 1c561c1f0f; fp:issue191_android_subtitle_index_test.go:14 | visible glitch | schema diff, Android emulator |
| PLY-46 | The HLS master for Android Matroska has no CODECS attribute; otherwise the muxed subtitle track is dropped | Android | b9a99d1f1b; fp:issue191_master_codecs_test.go:14 | visible glitch | scripted flow, Android emulator |
| PLY-47 | Plex Web receives text subtitles as ASS from `/subtitles/:/transcode/universal/start` (direct play) and `/video/:/transcode/universal/subtitles` (conversion); its renderer cannot read SRT | Plex Web, Desktop | fp:playback.go:430; fp:subtitles.go:817 | visible glitch | scripted flow, Plex Web |
| PLY-48 | HTML TV apps receive SRT there as declared by their subtitle profile, even if the fetch omits format and profile | LG | fp:lg_playback_test.go:492; fp:lg_playback_test.go:583 | visible glitch | scripted flow, real device |
| PLY-49 | Fire TV gets a WebVTT rendition in the master for text tracks, because it never fetches the decision's sidecar key | Fire TV | 46a4a7568c; fp:issue618_first_play_subtitles_test.go:27 | visible glitch | scripted flow, real device |
| PLY-50 | Apple HLS has WebVTT renditions in sync with the segment clock; Apple TV with a Matroska target reads text in-band | iOS, Apple TV | aff33cc5cc; f8f762a7b1; c23e48941f | visible glitch | scripted flow, AVPlayer (macOS), real device |
| PLY-51 | Subtitle bodies start within a few seconds and never pause long; ExoPlayer aborts after 8 s without data | Android, Fire TV | 3b89dd803f; fp:subtitles.go:1464 | visible glitch | scripted flow |
| PLY-52 | Cue times stay on the title's clock after resume and seek, whatever offset the client supplies | all | fp:subtitle_timeline_test.go:11 | visible glitch | scripted flow |
| PLY-53 | A subtitle that the client displays as "None" is never burnt in | Plex Web | aacd840109; fp:subtitle_burn_shown_test.go:12 | visible glitch | scripted flow |
| PLY-54 | Image subtitles are burnt when the client cannot draw them, else passed through in Matroska | all | fp:playback.go:411; fp:caps.go:500 | visible glitch | scripted flow, real device |
| PLY-55 | `PUT /library/metadata/{id}/subtitles` returns `X-Plex-Activity`, and after the response an ended activity event with that uuid follows; without it Plex Web's search modal spins forever | Plex Web | ca2b169331; fp:subtitles.go:695; fp:subtitles.go:700 | visible glitch | scripted flow, Plex Web |
| PLY-56 | A metadata re-read right after that PUT already contains the new track | Android TV | fp:subtitles.go:354; fp:version_flow_test.go:330 | visible glitch | scripted flow |
| PLY-57 | A failing subtitle search answers an empty container, not an error which the client repeats | all | fp:subtitles_test.go:408 | minor | scripted flow |
| PLY-58 | Subtitle upload follows PMS's status grammar (406 empty body, 500 missing title or extension, 400 bad format, 200 empty body) | Plex Web | fp:subtitles_test.go:513 | minor | schema diff |
| PLY-59 | `protocol=http` start (with and without extension) streams continuous Matroska; a range retry gives 416 and does not kill the running stream | Plex for Mac, Roku, PM4K | 37abd5411e; fp:handlers_http.go:14 | blocks play | scripted flow, real device |
| PLY-60 | The path prefixes `/video/:/`, `/music/:/`, `/audio/:/` work equally for decision, start, ping, stop | Plexamp | 311485a1a3 | blocks play | scripted flow |
| PLY-61 | Lyrics are delivered as simple LRC lines (one stamp per line) | Plexamp | fp:lyrics.go:97 | visible glitch | scripted flow |
| PLY-62 | Dialogue boost and loudness parameters are accepted and cause conversion only when active | all | docs/plex-adapter/audio-playback.md | minor | scripted flow |
| PLY-63 | Non-square pixel sources are displayed undistorted after conversion | TV apps | 1b0a0760f3 | visible glitch | scripted flow, real device |
| PLY-64 | The Media in a transcode decision states the container, protocol, codecs and size actually served, with source-only details dropped | Plex Web, Samsung, all | fp:handlers_dash.go:275; fp:playback.go:2455 | blocks play | schema diff |

### SES: HLS/DASH sessions, timeline, scrobble, notifications

| ID | Requirement (assertion) | Client(s) | Evidence | Severity | Test level |
|---|---|---|---|---|---|
| SES-01 | Master playlist points to `session/{id}/base/index.m3u8`; numbered segments and the init file exist for every reference | all HLS | ~docs/plex-api-notes.md; fp:routes.go | blocks play | scripted flow |
| SES-02 | The child playlist covers the whole title so that the resume point is on the playlist's clock, and the offset is not applied a second time | Roku, Apple TV | fp:playback.go:2797 | blocks play | scripted flow, real device |
| SES-03 | The first media playlist arrives faster than one target duration; AVPlayer hangs the item otherwise | iOS, Apple TV | fp:transcode_chaos_avplayer_test.go:135 | blocks play | scripted flow, AVPlayer (macOS) |
| SES-04 | Advertised BANDWIDTH is at least the peak segment rate, else AVPlayer aborts with error -12318 | iOS, Apple TV | 1020d6fa28 | blocks play | scripted flow, AVPlayer (macOS) |
| SES-05 | LG and VIDAA get a master with exactly one variant; ABR switches wedge the native demuxer in a seek loop | LG, VIDAA | 3bc9dae629; fp:playback.go:2875 | blocks play | scripted flow, real device |
| SES-06 | Roku gets about four ready segments in its opening burst and is not moved to an unbuffered rung before the first picture | Roku | fp:playback.go:2802; fp:playback.go:2864; fp:playback.go:2901 | blocks play | scripted flow, real device |
| SES-07 | No empty or malformed fragment is delivered; LG stops | LG | release-notes v0.3.9 (#434) | blocks play | scripted flow, real device |
| SES-08 | The DASH manifest is static over the full duration with number-based segments starting at 0, relative URLs, one video and one audio AdaptationSet | Plex Web, Samsung | internal/transcode/testdata/dash/pms-start.mpd; fp:handlers_dash.go:16 | blocks play | schema diff, Plex Web |
| SES-09 | An AdaptationSet has one codec and compatible rungs; Samsung rejects mixed ones after HTTP 200, without requesting any segment | Samsung | dd16f61a6d; docs/acceptance/i483-samsung-dash.md | blocks play | scripted flow, real device |
| SES-10 | With video copy, the DASH manifest states real segment durations | Plex Web | 313ac21166 | blocks play | scripted flow, Plex Web |
| SES-11 | A seek to a far segment keeps the session and is answered within the client's time-out | all | fp:handlers_dash_test.go:248; fp:handlers_dash.go:16 | blocks play | scripted flow, Plex Web |
| SES-12 | Two parallel DASH starts for the same item do not overwrite one another | Plex Web | c2481a2cda | blocks play | scripted flow, Plex Web |
| SES-13 | `ping` keeps a paused session alive and `stop` ends it; a stop that could not be carried out is not reported as success | all | ~docs/plex-api-notes.md; b9000bba20 | blocks play | scripted flow |
| SES-14 | A stop or timeline for the old session arriving after the new start does not end the new one | all; version/quality switch | 19c2f21a27; 741c4c504d | blocks play | scripted flow |
| SES-15 | Sessions without timelines but with segment fetches stay alive | iOS | d019de9f86 | blocks play | scripted flow, real device |
| SES-16 | Sessions with neither timeline nor fetch expire and free encoder and stream limit | all | fp:expired_entry_410_test.go | minor | scripted flow |
| SES-17 | `/:/timeline` accepts GET, POST and PUT, and answers a MediaContainer with content type | all | ~docs/plex-api-notes.md; fp:routes.go | blocks play | schema diff |
| SES-18 | When the server ends or fails playback, the next timeline answer has a termination code and text; otherwise Fire TV buffers forever | Fire TV, all | ~docs/acceptance/issue-315.md; fp:tautulli_compat_test.go:333 | blocks play | scripted flow, real device |
| SES-19 | A timeline with a position past the duration, or with the previous item's position, is no error and does not mark the title watched | all | bb4709c146; fp:handlers_state.go:241 | visible glitch | scripted flow |
| SES-20 | Timelines of trailers, pre-rolls and themes do not alter the feature's progress | all | 1d46a4fa33; fp:foreign_media_timeline_test.go:31 | visible glitch | scripted flow |
| SES-21 | A late playing timeline after stop does not resurrect the session | all | 5341cf40a7 | visible glitch | scripted flow |
| SES-22 | Watched is reached at 90 % of the duration; below that the item stays in progress, also after unscrobble. (Ether keeps a resume point from 60 s or 5 %; the PMS threshold is NOT established by its sources and should be measured) | all | fp:watch_offset_test.go:50; fp:transcode_chaos_http_hardware_test.go:80; cmd/plexparity/README.md | visible glitch | scripted flow |
| SES-23 | `/:/scrobble` and `/:/unscrobble` accept GET and PUT and return a body with Content-Type; tvOS treats a bare empty 200 as failure | Apple TV | 23d9fffb2a; fp:handlers_state.go:609 | visible glitch | scripted flow, real device |
| SES-24 | Websocket notifications are accepted at both `/:/websockets/notifications` and `/:/websocket/notifications`, also from the app.plex.tv origin | Plex Web, native apps, Tautulli | ~docs/plex-api-notes.md; fp:routes.go | visible glitch | scripted flow, Plex Web |
| SES-25 | Websocket messages are wrapped in NotificationContainer; the eventsource stream sends each entry bare | all | 25a4c170df; fp:notify.go:233 | visible glitch | scripted flow |
| SES-26 | Both streams are pinged about every 10 s; client pings are echoed at once | all | fp:notify.go:407; fp:notify.go:424; fp:notify_transport_test.go:117 | visible glitch | scripted flow |
| SES-27 | Library timeline entries carry item, parent, root and section ids as ratingKeys, not guids | all | fp:notify.go:544; fp:notify.go:551; fp:variants_test.go:895 | visible glitch | scripted flow |
| SES-28 | Each started activity gets an ended event and is gone from `/activities` before that event is sent | Plex Web | fp:activities.go:26 | visible glitch | scripted flow, Plex Web |
| SES-29 | `/status/sessions` rows have User, Player, Session, and for conversions TranscodeSession with the real decisions, also right after a quality change | Plex Web dashboard, Tautulli | 51225a1d6c; 583f933d9e; fp:session_decision_accuracy_test.go:102 | visible glitch | schema diff, scripted flow |
| SES-30 | The TranscodeSession key (`/transcode/sessions/{id}`) is fetchable | Mac embedded server | c909f0a50b; fp:playback.go:3285 | minor | scripted flow |
| SES-31 | Companion relay: a player without an open port polls `/player/proxy/poll`, gets commands, and its answers and timelines return to the controller, only within the same user | Samsung, HTPC, mobile as remote | 262c7cbb0f; fp:companion_relay.go:23 | visible glitch | scripted flow, real device |

### PQ: Play queues

| ID | Requirement (assertion) | Client(s) | Evidence | Severity | Test level |
|---|---|---|---|---|---|
| PQ-01 | `POST /playQueues` accepts `uri` in server:// and library:// form for item, show, season, collection, listing, and playlists | all | ~docs/plex-api-notes.md; fp:playqueue.go | blocks play | scripted flow |
| PQ-02 | The answer contains queue id, selected item id and offset, `playQueueSelectedMetadataItemID`, total count and version; iOS stops silently without the selected metadata id | iOS, all | 7fdde97bc9; fp:catchup_test.go:128 | blocks play | schema diff, real device |
| PQ-03 | Each queue row has its `playQueueItemID`, and the selected row full Media/Part/Stream data with the preselected tracks | iOS, Android, desktop | fp:bedrock_first_play_test.go:53; fp:bedrock_first_play_test.go:555 | blocks play | schema diff, scripted flow |
| PQ-04 | Queue creation does not wait for slow work | all | 3efcd94b38 | blocks play | scripted flow |
| PQ-05 | `key=` selects the start item, also outside the seeded season | Plezy | 5748a98c8e; fp:playqueue_key_outside_season_test.go | blocks play | scripted flow |
| PQ-06 | `continuous=1` for an episode continues with the following ones of the show | all | ~docs/plex-api-notes.md; fp:playqueue.go:346 | visible glitch | scripted flow |
| PQ-07 | `window`, `center`, `includeBefore`, `includeAfter` give the right part of the queue with true offset and count | all | 0389a157c0 | visible glitch | scripted flow |
| PQ-08 | `extrasPrefixCount` puts trailers or pre-rolls first, and the film still plays, also if the app goes directly from pre-roll to the film's start | iOS, all | fp:handlers_extras.go:433; fp:prerolls.go:224 | blocks play | scripted flow |
| PQ-09 | Shuffle, unshuffle, add, move and delete follow PMS's rules; shuffling is refused once the viewer has added own items | all | 53aacb3f75; fp:playqueue.go:640 | visible glitch | scripted flow |
| PQ-10 | Clearing keeps the playing item | all | 7d4e2011aa | visible glitch | scripted flow |
| PQ-11 | A queue lives as long as a long session | all | 81ceb40244; fp:queue_longevity_test.go | blocks play | scripted flow |
| PQ-12 | `type=audio` queues yield tracks with Parts | Plexamp | fp:playqueue.go:836; fp:playqueue_audio_test.go | blocks play | scripted flow |
| PQ-13 | Play on a show uses the OnDeck episode's key as queue uri; a uri without item is refused and the app shows a queue error | Plex Web | fp:show_play_test.go:8 | blocks play | scripted flow, Plex Web |

### LTV: Live TV and DVR

| ID | Requirement (assertion) | Client(s) | Evidence | Severity | Test level |
|---|---|---|---|---|---|
| LTV-01 | `/media/providers` contains the EPG provider only when the viewer has visible channels | all | 9f3d434a26 | visible glitch | schema diff |
| LTV-02 | One provider per server: Plex Web labels every local provider with the server name, so several look identical | Plex Web | docs/research/0312-livetv-guides/phase-1.md | visible glitch | Plex Web |
| LTV-03 | Provider shape differs per client: Android needs the DVR directory with pivots, others one keyed Live TV directory; the wrong shape gives duplicate or missing menu entries | Android; Plex Web and others | 1608ac3242; 9b30cad926; 0b45cc8997; c72286d7a4; fp:livetv_api.go:106 | visible glitch | scripted flow, Android emulator |
| LTV-04 | `/livetv/dvrs` lists DVR, devices and channel mapping with a refresh time, and an empty list if Live TV is off | all | 2ef11dc0c2; fp:livetv_api_test.go:167 | visible glitch | schema diff |
| LTV-05 | Grid programmes have their times and channel attributes on Media, not on the video | all | fp:livetv_api.go:3 | visible glitch | schema diff |
| LTV-06 | `onAir` is on the metadata of running programmes; iOS and Apple TV need it for the Watch button | iOS, Apple TV | d9f90d945d | blocks play | schema diff, real device |
| LTV-07 | Watch-now and discover routes of the provider answer with entries that have keys and identifiers | all | 398892e6cf; 5b875f8a01; a5d06edc98; 553034802b | visible glitch | schema diff |
| LTV-08 | Guide tabs come from GridChannelFilter (key, genreRatingKey, title) and the key returns channels, not programmes | Plex Web (others unverified) | docs/research/0312-livetv-guides/phase-1.md | visible glitch | Plex Web, real device |
| LTV-09 | The tune call answers with a MediaSubscription holding grab operation, Metadata and a Media array with codecs and uuid; native apps and Plex Web parse different layouts of it | Plex Web; iOS, Apple TV, Android | 5715cd527a; a35751cd22; fp:livetv_native.go:11; fp:livetv_api.go:1284 | blocks play | scripted flow, real device |
| LTV-10 | A failing tune reports its reason in the negotiated format at the tune call itself | all | fp:livetv_errors.go:30 | blocks play | scripted flow |
| LTV-11 | Plex Web plays live by DASH with fMP4; an error there is a decision document, since a bare 503 shows only "s1001 (Network)" | Plex Web | fp:livetv_api.go:1151; fp:livetv_api.go:1421 | blocks play | scripted flow, Plex Web |
| LTV-12 | Live segment URLs resolve correctly from the universal start path and carry their own grant; tvOS closes the session otherwise | Apple TV | a14d2407f8; fp:livetv_api_test.go:760 | blocks play | scripted flow, real device |
| LTV-13 | Codecs stay uniform within a live session after source changes | all | ac166fbc38 | blocks play | scripted flow, AVPlayer (macOS) |
| LTV-14 | Live sessions end after stop or idle time and free the tuner | all | 4a9694bfbd; fp:livetv_dash_test.go:143 | blocks play | scripted flow |
| LTV-15 | Channel search: `/library/search` returns the running programme with the channel name in its title; `/hubs/search` uses tunable Metadata with the provider as source | iOS, Apple TV, Android TV, Plex Web, Roku | 9b3f30d456; fp:livetv_search_test.go:208; fp:livetv_search.go:34 | visible glitch | scripted flow, real device |
| LTV-16 | DVR template, subscription, schedule, grabber and device routes have PMS's wire shape | all with DVR | 0ef47971b1; fp:livetv_dvr.go | visible glitch | schema diff |
| LTV-17 | After channel changes connected clients are told to reload lineup and guide | all | fp:livetv_api.go:327 | minor | scripted flow |
| LTV-18 | A channel's `key` and `id` are both valid in the tune path | Plezy | fp:livetv_api_test.go:148 | blocks play | scripted flow |
| LTV-19 | Live TV visibility of a viewer applies to grid, search and tune | shared users | fp:livetv_search_test.go:451; fp:livetv_dvr.go:182 | minor | scripted flow |

### DL: Downloads

| ID | Requirement (assertion) | Client(s) | Evidence | Severity | Test level |
|---|---|---|---|---|---|
| DL-01 | `allowSync`, the provider feature `subscribe` with flavour "download" and an item guid make the Download button visible in desktop apps | Plex for Mac/Windows | 8b4908813c; fp:desktop_downloads_test.go:41 | visible glitch | schema diff |
| DL-02 | `/downloadQueue` create, add, list, item decision, media, restart, delete follow the public API; deletes answer 204 | iOS, Android | 9551b1c8b4; bd9bc2a164; 5358791954 | visible glitch | scripted flow, real device |
| DL-03 | The decision of a download item describes the file that will be delivered | iOS, Android | 058558e5fc | visible glitch | scripted flow |
| DL-04 | Download media has fixed length, strong ETag, ranges and If-Range, so interrupted transfers resume | iOS | release-notes (#679) | visible glitch | scripted flow, real device |
| DL-05 | Failed items have an explicit error state and do not stay "processing" | iOS, Android | 3b5b97c2e6; 76d000daea | visible glitch | scripted flow |
| DL-06 | Chosen audio and subtitle tracks are contained in the downloaded file | iOS, Android | 78ebe453cf | visible glitch | scripted flow, real device |
| DL-07 | Queues are separated per user and device | all | fp:handlers_downloads_test.go:479 | minor | scripted flow |
| DL-08 | The desktop app downloads with its embedded server as a second client under another device id; that client may read metadata, subscription modes, parts and transcode session | Plex for Mac/Windows | 51b3380b15; fp:handlers_downloads.go:39; fp:issue341_followup_test.go:52 | visible glitch | scripted flow, real device |

### SET: Settings and preferences

| ID | Requirement (assertion) | Client(s) | Evidence | Severity | Test level |
|---|---|---|---|---|---|
| SET-01 | `/:/prefs` lists settings with typed `default`/`value` (JSON bool, int, string; XML 1/0), incl. the On Deck limits | all | fp:handlers_server.go:424; fp:handlers_library.go:83 | minor | schema diff |
| SET-02 | Settings writes answer success for the owner, even if ignored | Plex Web | fp:handlers_server.go:457 | minor | scripted flow |
| SET-03 | `/accounts` carries default audio and subtitle language and the subtitle mode in PMS's scale (0 manual, 1 with foreign audio, 2 always) | all | d1310c7872; fp:handlers_server.go:551 | visible glitch | schema diff |
| SET-04 | Language preferences preselect the tracks on the first play, equally in detail, queue, decision and start | Android TV, iOS, Apple TV | fp:issue459_initial_subtitle_test.go:78; fp:issue459_initial_subtitle_test.go:313 | visible glitch | scripted flow |
| SET-05 | Item-level prefs (`/library/metadata/{id}/prefs`) exist for movies and shows | Plex Web, mobile | testdata/conform/plex/manifest.json; fp:routes.go | minor | schema diff |
| SET-06 | The music resume preference is readable in the server prefs | Plexamp | fp:handlers_library.go:158 | minor | schema diff |

### MSC: Monitoring tools, robustness, miscellaneous

| ID | Requirement (assertion) | Client(s) | Evidence | Severity | Test level |
|---|---|---|---|---|---|
| MSC-01 | `/statistics/*` and `/devices` return rows for the dashboard | Plex Web | 90c367a039 | minor | Plex Web |
| MSC-02 | `/status/sessions/history/all` pages without repeats or gaps and filters like PMS | Tautulli, Tracearr | 6da0e9d702; fp:history_query_test.go:123 | visible glitch | scripted flow |
| MSC-03 | `personal=1` section queries return an empty list for kinds that do not exist, instead of repeating the movies | Tautulli | fp:handlers_library.go:2538; fp:tautulli_compat_test.go:344 | visible glitch | scripted flow |
| MSC-04 | Metadata reads of crawlers trigger no expensive work, and deep pages cost the same as the first | Tracearr, Tautulli, Kometa | fp:file_availability_test.go:239; fp:allleaves_page_cost_test.go:18 | minor | scripted flow |
| MSC-05 | A progressive stream to a player that pauses and keeps its connection open is not cut by a write time-out | Mac, Roku, TV | 469c538bff | blocks play | scripted flow |
| MSC-06 | Rating (`/:/rate`) is accepted with any of GET/PUT/POST | all | fp:routes.go | visible glitch | scripted flow |
| MSC-07 | Every test runs in JSON and XML and with all recorded client header sets | test tooling | fp:playback_contract_test.go:14; fp:corpus_contract_test.go:14 | minor | schema diff |
| MSC-08 | `HEAD` is valid on each GET route | all | fp:routes.go | minor | schema diff |

## Bugs that only (or finally) show on real devices

Common pattern: the server answers 200 to everything, and the app fails silently or with a generic text. HTTP tests can pin the known cases as regression rules, but cannot discover new ones.

| Class | Evidence | Why lower levels miss it | Device needed |
|---|---|---|---|
| Dolby Vision profile 7/8.1 in Matroska on tvOS/iOS: stream accepted, picture never rendered | e10da4be9e, 681dde9b5e | no request or error differs | Apple TV 4K, iPhone |
| Dolby Vision / HDR selection, tone, passthrough of TrueHD/DTS-HD | fp:issue191_regression_test.go:54, fp:caps.go:1076 | depends on display, HDMI chain, hardware decoder | Shield, Google TV, Apple TV, Fire TV |
| Declared but broken codecs: E-AC-3 copied into Matroska HLS freezes after the first segment | 1465765a42 | the app itself claims support; emulator lacks the Dolby decoder | Android phone |
| Silent audio when no Dolby sink is present | 9d0898f3e9 | playback "succeeds" | Roku, Google TV |
| Samsung's native DASH player rejects a manifest after HTTP 200 and requests nothing | dd16f61a6d, docs/acceptance/i483-samsung-dash.md | no client-side error is available | Samsung TV |
| Samsung's native player re-requests URLs without headers or token | 700cd66042, 2399fc1f8a, bc7b680bd6 | known now, so scriptable; was found only on TVs | Samsung TV |
| LG/VIDAA native HLS demuxer loops on ABR switches or stops on an empty fragment | 3bc9dae629, release-notes v0.3.9 (#434) | ffmpeg, hls.js and AVPlayer tolerate both | LG (webOS), VIDAA |
| HTML TV apps: "Unable to find setting item: MediaVersion", thrown in the app before any decision request | cc2a3fbba6, aed25814f5 | server sees no failed request | LG or Samsung (same code family) |
| Roku leaves to the home screen on an unexpected element, or crashes on a missing preference block | fd6e0ede6c, 37abd5411e | valid XML, 200 | Roku |
| Roku buffer behaviour: burst of cancelled requests at start, rung drift before first picture, progressive stalls | fp:playback.go:2864, fp:playback.go:2901, 37abd5411e | timing dependent | Roku |
| Guide logos fetched through Plex's cloud by native apps | 33f51b73bb, 248fcd5fad | the request never reaches the server | Apple TV, iOS, Android |
| Fire TV buffers for ever when a play fails without termination text; buffer underruns at 50-80 Mbps | ~docs/acceptance/issue-315.md, fp:bedrock_first_play.go:42 | app behaviour after the last request | Fire TV |
| What an app displays for an error text | ~docs/acceptance/issue-315.md | HTTP contract cannot prove rendering | all |
| Entitlement and paywall logic (Plex Pass, Remote Watch Pass), pinned libraries from plex.tv | ~docs/plex-client-behaviour.md, release-notes v0.4.0 | decided between app and plex.tv | any phone/TV on WAN |
| Guide tabs (GridChannelFilter) on native apps | docs/research/0312-livetv-guides/phase-1.md | ether itself never verified it | Android TV, Apple TV, Roku |
| Regressions by app updates (names and versions in the reports: tvOS 2026.18+, Android 2026.22, Roku 9.2x, Web 4.16x) | release notes | a frozen recording does not change | all, recurring |

What lower levels can cover well: AVPlayer rules (BANDWIDTH, first playlist timing, WebVTT renditions) with AVFoundation on a Mac, not on Windows or Linux; text subtitle and track-picker bugs of Android in an emulator (#191, #145, #389 are reproducible from app logic); everything of Plex Web in a browser with real codecs (Chrome and Edge instead of plain Chromium, Safari for HDR/HEVC).

Minimal device set suggested by this evidence (inference): one Android phone, one Android TV/Google TV or Fire TV, one Apple TV or iPhone, one Roku, one LG or Samsung TV.

## Endpoint inventory

Every route of ether's Plex front end (`fp:routes.go`, `fp:livetv_api.go`). All GET routes also answer HEAD. "ANY" = GET, PUT, POST, DELETE accepted.

- **Class**: core = without it an official app cannot connect, browse, play or keep watch state; optional = a feature or tool. The classification is ours (inference from the evidence above).
- **Recorded**: "R" = probed against the real PMS with all three recorded profiles (web, ios, appletv). "-" = no recording. Named clients = callers known from ether's logs, tests or comments. "all", "older apps", "tools" and the "Plex Web" entries on admin routes are assumptions (inference). No entry in this column comes from recorded app traffic.

### Server and account

| Method | Route | Purpose | Class | Recorded / known callers |
|---|---|---|---|---|
| GET | `/identity` | server id, version, claim state, without token | core | R; every app's connection test |
| GET | `/` | server attributes and capabilities | core | R |
| GET | `/media/providers` | providers, features, pinned-library navigation | core | R; Roku with includePreferences |
| GET | `/myplex/account` | link state with plex.tv | optional | R; Plex Web |
| PUT | `/myplex/refreshReachability` | re-check remote access | optional | Plex Web |
| GET | `/servers`, `/clients`, `/clients/profiles` | servers, reachable players, profile names | optional | Plex Web, controllers |
| GET | `/devices`, `/devices/{id}` | known devices | optional | Plex Web dashboard |
| GET | `/accounts`, `/accounts/{id}` | users with language preferences | optional | Plex Web, Tautulli, Tracearr |
| GET, PUT | `/:/prefs` | server settings | core (GET) | R |
| GET | `/system/agents` | metadata agents | optional | Plex Web |
| GET | `/activities` | running tasks | optional | Plex Web |
| DELETE, PUT | `/activities/{id}` | cancel a task | optional | Plex Web |
| GET, POST, DELETE | `/butler`, ANY `/butler/{task}` | scheduled tasks | optional | Plex Web |
| GET | `/security/token`, `/security/resources` | delegation token, resource info | optional | Samsung, Cast |
| GET / PUT | `/updater/status`, `/updater/check`, `/updater/apply` | update state | optional | Plex Web |
| ANY | `/sync` | legacy sync stub | optional | - |
| GET | `/:/websockets/notifications`, `/:/websocket/notifications` | event socket | core | Plex Web, native apps, Tautulli |
| GET | `/:/eventsource/notifications` | event stream (SSE) | core | apps and tools |
| GET | `/:/resources/*` | static resources, 404 | optional | - |
| GET | `/services/ultrablur/colors`, `/service/ultrablur/colors` | background palette for an image | optional | Apple TV |
| GET | avatar route | ether's own, replaces plex.tv thumbs | optional (not PMS) | Plex Web |

### Library and metadata

| Method | Route | Purpose | Class | Recorded / known callers |
|---|---|---|---|---|
| GET | `/library` | library root | optional | PM4K |
| GET | `/library/sections`, `/library/sections/all` | list of libraries | core | R |
| GET | `/library/sections/{s}` | section detail; with includeDetails the filter schema | core | Plex Web |
| GET | `/library/sections/{s}/all` | items, filters, sort, paging | core | R |
| PUT | `/library/sections/{s}/all` | bulk edit | optional | Plex Web |
| GET | `/library/sections/{s}/{allLeaves, unwatched, newest, recentlyAdded, recentlyViewed, recentlyViewedShows, onDeck, folder}` | fixed lists | optional | Tracearr (allLeaves), older apps |
| GET | `/library/sections/{s}/{search, autocomplete}` | search in a section | optional | older apps |
| GET | `/library/sections/{s}/{collections, collection, categories}` | collections tab | core | all |
| GET | `/library/sections/{s}/{genre, year, decade, contentRating, country, studio, label}` and `/{value}` | filter values and listings | core | all filter UIs |
| GET | `/library/sections/{s}/firstCharacter` | jump bar | core | Apple TV, iOS, Android |
| GET | `/library/sections/{s}/{sorts, filters}` | sort and filter definitions | core | older apps |
| GET | `/library/sections/{s}/prefs` | section settings | core | R |
| GET | `/library/sections/{s}/query/parse` | filter tree for the editor | optional | Plex Web |
| ANY | `/library/sections/{s}/refresh`; `/analyze`, `/emptyTrash` | maintenance | optional | Plex Web |
| GET | `/library/onDeck`, `/library/recentlyAdded` | global lists | core | R (onDeck) |
| GET | `/library/all`, `/library/all/top` | cross-library lookup, guid search | core | Discover, Tautulli |
| GET | `/library/search` | universal search | core | R; iOS, Apple TV, Android TV, Roku |
| GET | `/search` | legacy search | optional | tools |
| GET | `/library/metadata/{keys}` | detail; key list; plex:// guid | core | R |
| PUT, DELETE | `/library/metadata/{key}` | edit, delete | optional | Plex Web, mobile |
| GET | `/library/metadata/{key}/children` | seasons, episodes, tracks | core | R |
| GET | `/library/metadata/{key}/{allLeaves, grandchildren, parent, grandparent, onDeck}` | hierarchy | core (allLeaves) | all |
| GET | `/library/metadata/{key}/{related, similar}` | related titles | optional | all |
| GET | `/library/metadata/{key}/extras`, `/extras/all` | trailers and extras | optional | all |
| GET | `/library/metadata/{key}/theme/{v}` | theme music | optional | all |
| GET | `/library/metadata/{key}/tree` | Get Info | optional | Plex Web |
| GET | `/library/metadata/{key}/subscription/modes` | download options | optional | Plex for Mac/Windows |
| GET, PUT, POST | `/library/metadata/{key}/subtitles` | search, pick, upload subtitles | optional | Plex Web, Android TV, Apple TV |
| PUT | `/library/metadata/{key}/{refresh, analyze, match, matches, prefs}` (GET for matches) | maintenance, matching, item prefs | optional | Plex Web, Infuse (refresh) |
| GET, POST, PUT | `/library/metadata/{key}/{posters, arts, clearLogos, themes}`, PUT/POST `/poster`, `/art` | artwork choice and upload | optional | Plex Web, Kometa |
| GET | `/library/metadata/{key}/{thumb, art, poster, banner, clearLogo, logo, background, composite, squareArt}/{stamp}` | images | core | all |
| GET | `/library/metadata/{key}/users/top` | top viewers | optional | Plex Web |
| GET | `/library/metadata/{key}/ether/releases`, discovery poster, person image | ether's own | optional (not PMS) | - |
| GET | `/library/people/{id or tagKey}`, `/media` | person page | optional | R |
| GET | `/library/collections/{key}`, `/children`, `/items`, images | collections | core | R; Infuse (children) |
| GET | `/photo/:/transcode` | image scaling | core | all |

### Hubs, playlists, play queues

| Method | Route | Purpose | Class | Recorded / known callers |
|---|---|---|---|---|
| GET | `/hubs` | Home | core | R |
| GET | `/hubs/promoted` | Home rows per pinned library, Recommended tab | core | R; Infuse |
| GET | `/hubs/continueWatching`, `/items` | Continue Watching | core | R |
| GET | `/hubs/home/{continueWatching, onDeck, recentlyAdded}` | single Home rows | optional | - |
| GET | `/hubs/items`, `/hubs/items/{identifier}` | content and paging of one hub | core | Plex Web, Samsung |
| GET | `/hubs/sections/{s}`, `/promoted`, `/continueWatching/items`, `/popular` | library page | core | R (base route) |
| GET | `/hubs/search`, `/hubs/search/voice` | hub search | core | R; Plex Web |
| GET | `/hubs/metadata/{key}`, `/related`, `/postplay` | detail page rows, after-play screen | core | all |
| GET | `/playlists`, `/playlists/all`, `/playlists/sorts` | playlists | core | all |
| GET, PUT, DELETE | `/playlists/{key}` | one playlist | core (GET) | R |
| POST | `/playlists`, `/playlists/upload` | create, import | optional | Plex Web, mobile |
| GET, PUT, DELETE | `/playlists/{key}/items`, `/items/{item}`, `/items/{item}/move` | content and order | core (GET) | all |
| POST | `/playQueues` | create a queue | core | all |
| GET, PUT | `/playQueues/{id}` | read window, add items | core | all |
| PUT | `/playQueues/{id}/{shuffle, unshuffle, reset}` | order | optional | all |
| DELETE, PUT | `/playQueues/{id}/items`, `/items/{item}`, `/items/{item}/move` | edit | optional | all |

### Playback and watch state

| Method | Route | Purpose | Class | Recorded / known callers |
|---|---|---|---|---|
| GET | `/{video, music, audio}/:/transcode/universal/decision` | playback decision | core | R (video); Plexamp (music) |
| GET | `.../universal/start.m3u8` | HLS master | core | Apple, Android, LG, Roku, Samsung live |
| GET | `.../universal/start.mpd` | DASH manifest | core | Plex Web, Samsung |
| GET | `.../universal/start`, `start.{mkv, mp4, mp3, aac, m4a, flac, opus, ogg, wav}` | progressive stream | core for Mac, Roku, Plexamp | Plex for Mac, Roku, PM4K, Plexamp |
| GET | `.../universal/session/{s}/...` | playlists, init, segments | core | all converting players |
| GET | `.../universal/subtitles`, `/subtitles/:/transcode/universal/start` | converted subtitle stream | core | Plex Web, LG |
| ANY | `.../universal/ping`, `/stop` | keep alive, end | core | all |
| GET | `/transcode/sessions`, `/{s}` | active conversions | optional | Mac embedded server, dashboard |
| GET | `/library/parts/{id}/{stamp}/{file}`, `/{stamp}/`, `/{file}`, `/library/parts/{id}` | original file with ranges | core | all; PM4K without file name |
| PUT, POST | `/library/parts/{id}` | choose audio/subtitle | core | all |
| GET | `/library/parts/{id}/indexes/{index}`, `/{offset}` | seek previews | optional | all, Tautulli |
| GET, PUT, DELETE | `/library/streams/{id}` | external subtitle | core (GET) | all |
| ANY | `/:/timeline` | progress report, returns terminations | core | all |
| ANY | `/:/progress` | legacy progress | optional | older apps, scripts |
| ANY | `/:/scrobble`, `/:/unscrobble` | watched state | core | all |
| ANY | `/:/rate` | star rating | optional | all |
| ANY | `/actions/removeFromContinueWatching` | remove from row | optional | Fire TV, Plex Web |
| GET | `/status/sessions` | now playing | optional | R; Plex Web, Tautulli |
| GET, DELETE | `/status/sessions/history/all`, `/history/{id}`, `/history` | history | optional | Tautulli, Tracearr |
| ANY | `/status/sessions/terminate`, `/terminate/player` | end a stream | optional | Plex Web, Tautulli |
| GET | `/statistics/{bandwidth, resources, media}` | dashboard | optional | Plex Web |
| ANY | `/player/*` incl. `/player/proxy/{poll, response, timeline}` | Companion relay | optional | Samsung, HTPC, mobile as controller |

### Downloads

| Method | Route | Purpose | Class | Recorded / known callers |
|---|---|---|---|---|
| POST | `/downloadQueue` | get or create the device's queue | optional | iOS, Android |
| GET | `/downloadQueue/{q}`, `/items`, `/items/{i}` | state | optional | iOS, Android |
| POST | `/downloadQueue/{q}/add`, `/items/{i}/restart` | add, retry | optional | iOS, Android |
| DELETE | `/downloadQueue/{q}/items/{i}` | remove | optional | iOS, Android |
| GET | `/downloadQueue/{q}/item/{i}/decision`, `/media` | description and file | optional | iOS, Android |

### Live TV and DVR

| Method | Route | Purpose | Class | Recorded / known callers |
|---|---|---|---|---|
| GET | `/livetv/dvrs`, `/livetv/dvrs/{d}` | DVR, devices, lineup | core for Live TV | all |
| GET, PUT | `/livetv/dvrs/{d}/prefs` | DVR settings | optional | Plex Web |
| POST | `/livetv/dvrs/{d}/channels/{c}/tune` | start a channel | core for Live TV | all |
| GET, DELETE | `/livetv/sessions`, `/{s}` | live sessions | core for Live TV | all |
| GET | `/livetv/sessions/{s}/{consumer}/...` | live playlist, DASH parts, segments | core for Live TV | all |
| GET | `/{provider}`, `/{provider}/sections`, `/sections/{s}/all` | EPG provider root | core for Live TV | all |
| GET | `/{provider}/lineups/dvr/channels`, `/featured`, `/guides/{g}/channels`, `/categories/{c}/channels` | channels and guide tabs | core for Live TV | Plex Web, native |
| GET | `/{provider}/grid` | guide | core for Live TV | all |
| GET | `/{provider}/metadata/{p}`, `/channels/{c}` | programme, channel | core for Live TV | all |
| GET | `/{provider}/hubs`, `/hubs/sections/home`, `/discover`, `/promoted`, `/search`, `/library/search` | What's On, search | core for Live TV | all, Roku (search) |
| GET | `/{provider}/watchnow`, `/all`, `/tonight`, `/categories/{c}` | on now | optional | Android |
| GET | `/livetv/channels/{c}/logo.{svg, png}`, signed `/livetv/logos/{c}/{sig}` | logos (the signed one is ether's own) | core for Live TV | native apps via Plex's cloud |
| GET | `/livetv/guide.xml`, `/livetv/epg/{channels, lineupchannels, channelmap}` | EPG set-up | optional | Plex Web |
| GET | `/media/grabbers`, `/media/grabbers/devices`, `/{d}`, `/channels`, `/channelmap` | tuners | optional | Plex Web |
| GET, DELETE | `/media/grabbers/operations/{op}` | running recordings | optional | Plex Web |
| GET, POST | `/media/subscriptions`, `/template`, `/scheduled`, `/process` | recording rules | optional | all with DVR |
| GET, PUT, DELETE | `/media/subscriptions/{id}` | one rule | optional | all with DVR |

## Gaps in this catalogue

- PMS's resume threshold and the exact client time-outs (except Plex Web about 2 s, Samsung 30.5 s, ExoPlayer 8 s for subtitles) are not established by ether's sources.
- iOS, Apple TV and Plex for Windows connection selection was never analysed; only Plex Web's was, from its bundle.
- Ether's multi-version decision (full Media list in the decision) deliberately departs from PMS, which returns only the selected Media (`docs/acceptance/version-slots.md`). For our bridge the PMS form is the safer start.
- Some commits have no description; for these the evidence is the subject and the changed tests only.
- Watch Together, Plex Cast receiver, VR and photo libraries are practically not covered by ether.
