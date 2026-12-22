# Plex and Jellyfin side by side: what one client asks of each

Source: Plezy (GPL-3.0) at `b3d4e66`, read only. Behaviour is described in our own words; only protocol names are quoted. Compared with mediastorm's Jellyfin bridge (`momo`, `9af5af15`) and the plexlab flows (`72e4b54`).

**How to read it**

- "Plezy reads X" is read in its source. "Measured (Plezy)" means a comment or test in Plezy says it was measured on a real PMS (mostly 1.43); we have not repeated it. *Inferred* marks our own conclusion.
- Nothing here was run. A path Plezy uses is evidence that a client needs it, not proof of what PMS answers.
- Requirement ids (CON-01 ...) refer to `PLEX_CLIENT_REQUIREMENTS.md`; what is written there is not repeated.
- "Lab" = covered by a plexlab flow: yes / partly / no.

**Short file names**

| Short | File |
|---|---|
| PC | `plezy/lib/services/plex_client.dart` |
| LT, PQ, PL, CO, ME | `plezy/lib/services/plex_client/parts/` `live_tv`, `play_queues`, `playlists`, `collections`, `metadata_edit` `.dart` |
| PMg | `plezy/lib/services/plex_mappers.g.dart` |
| PM, PPM | `plezy/lib/services/plex_mappers.dart`, `plex_playback_mapper.dart` |
| AU | `plezy/lib/services/plex_auth_service.dart` |
| WS | `plezy/lib/services/library_events/plex_library_event_socket.dart` |
| VP | `plezy/lib/screens/video_player/parts/live_tv.dart` |
| JB, JP, JL, JD, JC, JX | `plezy/lib/services/jellyfin_client/parts/` `browse`, `playback`, `live_tv`, `live_tv_dvr`, `collections`, `playlists` `.dart` |
| MBP | `plezy/lib/services/media_browser_paths.dart` |
| Bridge files | `mediastorm-deploy/backend/internal/jellyfinbridge/` |

---

## 1. Parity table

### Connection, login, libraries

| # | Feature | Plex request(s) and fields read | Jellyfin request(s) | Bridge | Lab |
|---|---|---|---|---|---|
| 1 | Reachability, identity | `GET /` with token: 200 decides, `transcoderVideo` (PC:803-862, 307-316); health `GET /` (PC:1068). `GET /identity` without token: `machineIdentifier` must equal the known id before failover (PC:3387-3402) | `/System/Info/Public` (jellyfin_client.dart:616) | yes: h_system.go, discovery.go | yes |
| 2 | Login | plex.tv only: `POST /api/v2/pins?strong=true`, poll `/pins/{id}` for `authToken` (AU:155-193); `GET clients.plex.tv/api/v2/resources?includeHttps&includeRelay&includeIPv6` -> `provides`, `name`, `clientIdentifier`, `accessToken`, `owned`, `connections[]{protocol,address,port,uri,local,relay,IPv6}` (AU:227-260, 371-452, 1037-1072) | `/Users/AuthenticateByName`, `/QuickConnect/*`, `/Users/AuthenticateWithQuickConnect` (jellyfin_auth_service.dart:137-330) | yes: auth.go, quickconnect.go | partly (fakeplextv serves these; no flow asserts the client side) |
| 3 | Profiles | `GET /api/v2/home/users` -> `users[]{id,uuid,title,protected,admin,restricted,hasPassword}`; `POST /home/users/{uuid}/switch?pin=` -> only `authToken` (AU:301-333); then `GET /` and `/media/providers` with the new token (PC:3411-3449) | sign in as another user | yes: one Jellyfin user per profile, PIN as password (h_users.go, auth.go) | no |
| 4 | Libraries | `GET /media/providers`: `MediaProvider[]{identifier,Feature[]{type,key,Directory[]{id,key,title,type,subtype,agent,scanner,language,uuid,updatedAt,hidden,hubKey}}}` (PC:670-768); fallback `GET /library/sections` (PC:1128) | `/Users/{id}/Views` (JB:334) | yes: views.go | yes |
| 5 | Browse, paging | `GET /library/sections/{id}/all` with `X-Plex-Container-Start/Size`, `type`, `sort`, `includeCollections=1` (PC:1132-1149). Total: header `X-Plex-Container-Total-Size`, then `totalSize` (PC:1021-1035) | `/Items?ParentId&StartIndex&Limit` -> `Items`, `TotalRecordCount` (JB:388) | yes: library.go, browse.go | yes |
| 6 | Filters | `.../all?includeMeta=1` + Start=0 + Size=0 -> `Meta.Type[]{type,active,Field[]{key,type,title,subType}}`, `Meta.FieldType[]{type,Operator[].key}` (PC:4202-4222, 4263-4360); values `/library/sections/{id}/{field}?type=` (PC:2371, 4383); old form `/filters` (PC:2341) | `/Items/Filters`, `/Genres`, `/OfficialRatings`, `/Tags`, `/Years` (JB:515-592) | yes: filters.go (no `/Tags`, `/OfficialRatings` route) | partly (`/filters`, `/genre`, `/year`, `year=`; no Meta) |
| 7 | Sort, jump bar | `/sorts` -> `Directory[]{key,descKey,title,defaultDirection}` (PC:2409); `/firstCharacter?type&filters` -> `key,title,size` (PC:2356) | fixed `SortBy` list; `NameStartsWith` | yes: browse.go, filters.go | partly (lists exist; counts not compared) |
| 8 | Genre tiles | `/library/sections/{id}/categories` -> `Directory[]{title,key,thumb}`; the genre id is in `key`, art and tint in `thumb` (PC:4233-4259) | `/Genres` + images (JB:515-541) | yes: filters.go | no |
| 9 | Folders | `/library/sections/{id}/folder?includeCollections=0`: folder rows by `/folder` in `key` (PC:2773-2796, 4644-4655) | `/Items?ParentId&Recursive=false` (JB:1189) | partly: local.go | no |
| 10 | Library maintenance | `GET .../refresh`, `?force=1`, `PUT .../emptyTrash`, `GET .../analyze` (PC:2799-2816); `GET/DELETE /activities` (PC:1087-1119) | `/Items/{id}/Refresh` (JB:745-763) | no (nothing to scan) | no |

### Home, search, detail

| # | Feature | Plex request(s) and fields read | Jellyfin request(s) | Bridge | Lab |
|---|---|---|---|---|---|
| 11 | Home rows | The `promoted` feature's key, else home `hubKey`, else `/hubs`, with `count`, `includeGuids=1` (PC:2578-2586); per library `/hubs/sections/{id}` (PC:2564). `Hub[]{key,title,type,hubIdentifier,size,more,Metadata,Directory}` (PMg:81-89). "More": the hub's `key`, paged (PC:2598-2675) | rows made in the client from `/Users/{id}/Items/Latest`, `/Items`, NextUp (JB:2154-2305, 2499) | yes: items.go, catalog.go | yes |
| 12 | Continue Watching / Next Up | One list: the `continuewatching` feature's key, else `/hubs?identifier=home.continue,home.ondeck` (PC:1653-1672); one row per show, the one with `viewOffset` wins; missing logos by `/library/metadata/{ids}` -> `Image[]{type:clearLogo,url}` (PC:1675-1746) | two lists: `/UserItems/Resume` (MBP:50), `/Shows/NextUp` (JB:801, 1931) | yes: items.go | partly (position and presence; no next episode after finishing) |
| 13 | Remove from Continue Watching | `PUT /actions/removeFromContinueWatching?ratingKey=` (PC:2236) | none on Jellyfin; Emby `HideFromResume` (MBP:96) | no route (mediastorm itself has the flag, playstate.go:36) | no |
| 14 | Search | `/library/search?query&limit&searchTypes=movies,tv,music,otherVideos&includeCollections=1&includeExternalMedia=1` -> `SearchResult[].Metadata` (one object each), `librarySectionID` (PC:1600-1647) | `/Items?SearchTerm` per kind (JB:1477-1523) | yes: search.go | no (only `/hubs/search`) |
| 15 | People | `/library/search?searchTypes=people` -> `SearchResult[].Directory{type:tag,tagType 6/4,id,tag,thumb,librarySectionID}` (PC:4521-4551); titles `/library/people/{id}/media`, paged (CO:56); biography: `tagKey` from `/library/people/{id}`, then `discover.provider.plex.tv` (CO:254-271) | `/Persons`, `/Items?PersonIds`, `/Users/{id}/Items/{personId}` (JB:1606-1669, 1851) | yes: search.go, items.go | no |
| 16 | Detail | `/library/metadata/{id}?includeChapters&includeMarkers&includeOnDeck&checkFiles&includeStreams` (PC:1262-1313); fields PMg:91-165 | `/Users/{id}/Items/{id}` (JB:853) | yes: items.go | yes |
| 17 | Seasons, episodes | `/children?includeStreams=1`, every page (PC:1753-1775); all episodes `/grandchildren?includeStreams=1` on show **and** season (PC:1780-1791) | `/Shows/{id}/Seasons`, `/Shows/{id}/Episodes` (JB:964, 1101) | yes: items.go | partly (no `/grandchildren`) |
| 18 | Extras, trailers | `/library/metadata/{id}/extras` -> `extraType`, `subtype` (PC:1796); `primaryExtraKey` names the trailer | `LocalTrailers`, `SpecialFeatures` (MBP:79-85) | partly: both routes answer empty (routes.go:87-88); `RemoteTrailers` on the item (trailers.go) | no |
| 19 | Related | `/hubs/metadata/{id}/related?count=` (PC:2590) | `/Items/{id}/Similar` (JB:2349) | yes: extras.go | no |
| 20 | External ids | `?includeGuids=1` -> `Guid[].id` (`imdb://` ...), old `guid` forms (PC:4823-4840); reverse `/library/all?guid=a,b&type=&includeGuids=1` (PC:4990-5012) | `ProviderIds` on the item; Plezy notes that Jellyfin dropped `anyProviderIdEquals` (JB:1684) | yes: items.go | no |
| 21 | Images | `/photo/:/transcode?width&height&minSize&upscale=0&url&X-Plex-Token` (PC:4748-4787); `minSize=1` fills, `0` fits (logos) | `/Items/{id}/Images/{type}/{n}?tag&fillWidth...` | yes: images.go, imageinfo.go | yes (only `minSize=1&upscale=1`) |

### Playback

| # | Feature | Plex request(s) and fields read | Jellyfin request(s) | Bridge | Lab |
|---|---|---|---|---|---|
| 22 | Decision | `GET /video/:/transcode/universal/decision` (PC:3127-3207) -> `generalDecisionCode`, `transcodeDecisionCode`, `mdeDecisionCode` (PC:3318-3352), `Metadata[0].Media[0].container` (PC:3098-3108) | `POST /Items/{id}/PlaybackInfo` + DeviceProfile (JP:905) | yes: playback.go, deviceprofile.go | yes |
| 23 | Direct play | base + `Part.key` + token (PPM:87-91); needs no decision | `/Videos/{id}/stream?Static=true` (jellyfin_playback_urls.dart) | yes: stream.go | yes |
| 24 | Transcode | the decision's parameters on `/start.m3u8`, never `offset` (PC:2906-2914); fMP4 first, then `mpegts` with H.264 (PC:2915-2972) | the `TranscodingUrl` given | yes: playback.go | yes (fMP4/TS echo not asserted) |
| 25 | Keep alive, stop | `GET .../ping?session=` while paused (PC:2227). Plezy never calls `.../stop`; a `stopped` timeline is its only end signal | `/Sessions/Playing/Ping`; `DELETE /Videos/ActiveEncodings` (JL:180) | yes: stopplayback.go | partly (`stop` only) |
| 26 | Versions, parts | `Media[]{id,videoResolution,videoCodec,bitrate,...}`, several `Part` = one film in files (PM:1319-1378); parts with `exists`/`accessible` false are skipped | `MediaSources[]` | yes: versions.go, presetversions.go | partly (a title with two versions is listed; the second is never played, no title in several files) |
| 27 | Audio, subtitle choice | `PUT /library/parts/{id}?audioStreamID=` or `subtitleStreamID=`, with `&allParts=1`, must be 200 (PC:1449-1470); audio also as `audioStreamID` in the decision | stream indexes in PlaybackInfo and reports | yes: playback.go, trackmemory.go | yes |
| 28 | External subtitles | `Stream.key` + `.{ext}?encoding=utf-8&X-Plex-Token` (PC:4069-4095); no `key` = embedded = burn | `/Videos/{id}/{source}/Subtitles/{n}/Stream.{ext}` or `DeliveryUrl` | yes: stream.go, subtitle_cues.go | no |
| 29 | Subtitle search | `GET /library/metadata/{id}/subtitles?language&hearingImpaired&forced` -> `Stream[]`; `PUT` the same path with `key,codec,language,providerTitle`; then polls the detail (PC:1472-1525) | not used | no | no |
| 30 | Chapters | `Chapter[]{id,index,startTimeOffset,endTimeOffset,tag,thumb}` in ms; without `id` a chapter is dropped (PM:1499-1519) | `Chapters[]{StartPositionTicks,Name}` | yes: chapters.go | yes |
| 31 | Intro, credits | `Marker[]{id,type,startTimeOffset,endTimeOffset}`, all four needed (PM:1521-1535); `enableCreditsMarkerGeneration` 0 switches credits off (PM:1453) | `/MediaSegments/{id}` (JP:193) | yes: extras.go (`handleMediaSegments`) | no |
| 32 | Seek previews | `GET /library/parts/{id}/indexes/sd`, a whole BIF (PC:1812-1822); asked without looking at `Part.indexes` | `Trickplay` item field + `/Videos/{id}/Trickplay/{w}/{n}.jpg` | yes: trickplay.go | no |
| 33 | Progress | `POST /:/timeline?ratingKey&key&time&state&duration[&offline&updated&continuing]` every 10 s, header `X-Plex-Session-Identifier` (PC:2174-2217); reads `terminationCode`, `terminationText` | `/Sessions/Playing`, `/Progress`, `/Stopped` (JP:1136-1195) | yes: playstate.go, playback.go | partly (GET only, no session rule) |
| 34 | Watched | `GET /:/scrobble`, `/:/unscrobble` with `key`, `identifier` (PC:2151-2165) | `POST/DELETE /UserPlayedItems/{id}` (MBP:54) | yes: items.go, playstate.go | yes |
| 35 | Play queue | `POST /playQueues?type&uri&shuffle&repeat&continuous&key` (or `playlistID`) -> numeric `playQueueID`, `playQueueVersion`; `playQueueSelectedItemID`, `playQueueTotalCount`, `playQueueItemID` (PQ:4-76); `GET /playQueues/{id}?center&window&includeBefore&includeAfter` (PQ:94) | none; order from `/Shows/{id}/Episodes` | no (not needed there) | partly (no `key`, shuffle, center) |
| 36 | Sessions, remote control | none in Plezy; termination by row 33 | `/Sessions/Capabilities/Full` (jellyfin_client.dart:515); no remote commands | partly: nowplaying.go, stopplayback.go; `/Sessions` lists only the caller's own | partly (`/status/sessions`) |

### Lists, editing, live

| # | Feature | Plex request(s) and fields read | Jellyfin request(s) | Bridge | Lab |
|---|---|---|---|---|---|
| 37 | Playlists | `GET /playlists?playlistType&smart`, `/{id}`, `/{id}/items` (PL:13-35); `POST /playlists?type&title&smart=0&uri` (or `playQueueID`) -> `Metadata[0]` (PL:109); `PUT .../items?uri`, `DELETE .../items/{playlistItemID}`, `PUT .../move?after=` with 0 = first (PL:139-178); `DELETE` (PL:122) | `/Items?IncludeItemTypes=Playlist`, `/Playlists/*` (JX:43-189) | yes: lists.go | no |
| 38 | Collections | `/library/sections/{id}/collections`, `/library/collections/{id}/children` (max. 120 a page, CO:73-76), `POST /library/collections?type&title&smart=0&sectionId&uri`, `PUT .../items?uri`, `DELETE .../items/{id}`, `DELETE` (CO:27-350) | `/Items?IncludeItemTypes=BoxSet`, `/Collections/*` (JC:26-185) | yes: lists.go | no |
| 39 | Rating | `PUT /:/rate?key&identifier&rating`, 0-10, -1 clears (PC:4603-4613); read back as `userRating` | `/UserItems/{id}/Rating` thumbs (MBP:75) | no route | no |
| 40 | Favourites | none; Plezy declares it unsupported on Plex (PC:4616) | `/UserFavoriteItems/{id}` (MBP:71) | yes: favorites.go | no |
| 41 | Metadata edit | `PUT /library/sections/{s}/all?type&id&{f}.value&{f}.locked` (ME:64); `/matches`, `/match`, `/unmatch`, `/posters`, `/poster?url=`, `/prefs` (ME:106-184) | `POST /Items/{id}`, `/Items/{id}/RemoteImages` (jellyfin metadata_edit.dart:6-96) | no | no |
| 42 | Delete | `GET /` -> `allowMediaDeletion`, missing = off; `DELETE /library/metadata/{id}` (PC:2240-2296) | `DELETE /Items/{id}`, `CanDelete` | partly: lists and recordings only (lists.go:300) | no |
| 43 | Downloads | the direct part URL and external subtitles, no `/downloadQueue` (PC:5117-5160) | the static stream | `CanDownload` false, stream works (catalog.go:454) | yes (same URL as row 23) |
| 44 | Server settings | `GET /:/prefs` -> `Setting[]{id,value}`, uses `LibraryVideoPlayedThreshold` (PC:2311, 503); `/library/sections/{id}/prefs` (PC:2335) | fixed 90 % | yes: fixed 90 % (playstate.go) | no |
| 45 | Change notifications | websocket `/:/websockets/notifications?X-Plex-Token=`: `NotificationContainer{type:timeline,TimelineEntry[]{identifier,state 5,type,sectionID,itemID}}` (WS:8-78) | `/socket`: `LibraryChanged`, `UserDataChanged` | yes: socket.go, dvr_events.go | no |
| 46 | Music, lyrics, stations | `/music/:/transcode/universal/*` (PC:3004-3264), `Stream` type 4 `?format=xml` (PC:3713-3768), station queue (PC:3699) | `/Artists`, `/Audio/*`, `InstantMix` | answers empty (no music in mediastorm) | no |
| 47 | Live TV: channels, guide | `/livetv/dvrs`, `/{provider}/lineups/dvr/channels`, `/{provider}/grid` (LT:175, 223-232, 301-314); see section 2 | `/LiveTv/Channels`, `/LiveTv/Programs` (JL:31, 68) | yes: livetv.go, guide_details.go | partly (`dvrs`, provider; no channels, no grid) |
| 48 | Live TV: play, seek, stop | `POST .../tune`, decision + `start.m3u8`, timeline (LT:550, 701-843, 94-170) | PlaybackInfo with `AutoOpenLiveStream`, `/LiveStreams/Close` (JL:162-330); no time shift | yes: livetv.go, livetv_catchup.go | partly (tune and picture; no seek, no timeline) |
| 49 | Live TV: on now | `/{provider}/hubs/discover?count&includeStations=1...` (LT:360) | not used by Plezy; Jellyfin has `/LiveTv/Programs/Recommended` | yes: livetv.go | no |
| 50 | Favourite channels | plex.tv cloud: `epg.provider.plex.tv/settings/favoriteChannels` (LT:3-4, 854-893) | favourite flag of the channel | yes: favorites.go, livetv_state.go | no |
| 51 | Recordings, rules | `/media/subscriptions*`, `/media/grabbers/operations/{id}` (LT:453-538) | `/LiveTv/Timers*`, `/LiveTv/SeriesTimers*` (JD:67-265) | yes: dvr*.go | `recording`, bridge only |
| 52 | Capabilities | per server only: `transcoderVideo`, `allowMediaDeletion`, `/media/providers` features, DVR present. Everything else is fixed per server kind (server_capabilities.dart:89-127) | same table, Jellyfin column | yes: clientcaps.go | yes |

**What the table says.** Most of the Plex bridge can reuse what the Jellyfin bridge already has. New for Plex are: play queues (35), one merged Continue Watching with removal (12, 13), ratings (39), hubs as server objects with keys (11), filter schema (6), BIF instead of tiles (32), the capture buffer (48), recording templates (51), and login through plex.tv (2, 3).

---

## 2. Live TV and recordings on Plex in detail

### 2.1 Finding the parts

1. `GET /media/providers`. An entry counts as a guide if its `protocols` string **contains** `livetv` and it has a `Feature` of type `grid` with a `key` (PC:745-759). Kept: `identifier`, that `key`, and the provider's numeric `id`. No `grid` feature means an empty guide without any error.
2. `GET /livetv/dvrs` -> `Dvr[]{key,lineup,lineupTitle,lineupURL,ChannelMapping[]{channelKey,enabled}}` (LT:173-188). Each DVR becomes its own source; one DVR is enough to show Live TV (multi_server_provider.dart:296-325). A timeout or 5xx keeps the last known state, a 401/403/404 removes Live TV.
3. `ChannelMapping` is read on the `Dvr`, else on the container. **Our real server puts it inside `Device`** (livetv flow), where Plezy does not look; it then shows every channel of the line-up, also disabled ones (live_tv_screen.dart:311-324, 420). If a bridge sends it on the `Dvr`, then `channelKey` must equal the channel's `key` or the channel disappears.
4. Provider identifiers seen in Plezy's tests for real servers look like `tv.plex.providers.epg.cloud:2`; our XMLTV line-up is `lineup://tv.plex.providers.epg.xmltv/...`. The DVR's `lineup` is compared with the provider's identifier or grid path; without a match all providers are asked (LT:256-260). *Inferred:* with XMLTV it never matches.

### 2.2 Channels

- `GET /{provider identifier}/lineups/dvr/channels` (LT:223, 244). If the identifier starts with `tv.plex.providers.epg`, `GET /lineups/plex/channels` is tried first; an error or an empty list falls through (LT:225-241). A bridge may answer 404 there.
- Rows under `Channel` or `Metadata`. Per row (livetv_channel.dart:8-26):

| Field | Use | Trap |
|---|---|---|
| `key` (else `ratingKey`, `identifier`, `id`, `channelIdentifier`) | goes into the tune path, joins the guide | must be a JSON **string**; a number throws and the **whole list of that provider** is lost |
| `identifier` (else `id`, `channelIdentifier`) | second key for joining the guide | string |
| `callSign`, `title`, `thumb`, `art` | label and logo; `callSign` wins over `title` | strings |
| `number`, `channelNumber` | order and label | strings; `channelVcn` and `vcn` may be numbers |
| `hd`, `drm` | badge | tolerant |

### 2.3 Guide grid

- Request: `GET {grid key}?endsAt>={from}&beginsAt<={to}`. Read precisely: the parameter **names** are `endsAt>` and `beginsAt<` (operator is part of the name), the values are epoch **seconds** (LT:301-307). So it asks for everything overlapping the window. Encoded: `endsAt%3E=...&beginsAt%3C=...`.
- Plezy sends **no** `type`, no channel filter and no paging here. One request covers all channels.
- Window: from one hour before the last half hour, 6 hours long (guide_tab.dart:405-415); reloaded on shifting.
- Answer: `MediaContainer.Metadata[]`, additionally `Hub[].Metadata[]`; both must be lists (LT:330-346).
- **One `Metadata` may hold several `Media`: each `Media` is one airing** and becomes its own programme (LT:262-281). So the item is the programme, `Media` is the broadcast.

| Field | Where | Use |
|---|---|---|
| `beginsAt`, `endsAt` (s, number or string) | `Media[]`; also accepted on the item | position; missing = block without length |
| `channelIdentifier` | `Media[]`, else `Channel[0].id` | must equal the channel's `key` or `identifier`, else the programme is shown nowhere (live_tv_matching.dart:4-17) |
| `channelCallSign`, `premiere` | `Media[]` | label, badge |
| `ratingKey`, `guid`, `key` | item, strings | recording needs `guid`; `ratingKey` is the percent-encoded guid (`plex%3A%2F%2Fepisode%2F...`), `key` is `/{provider}/metadata/{ratingKey}` |
| `type`, `title`, `grandparentTitle`, `parentTitle`, `index`, `parentIndex`, `year`, `summary`, `thumb`, `grandparentThumb`, `art`, `live` | item | texts must be strings |
| `subscriptionID`, `grandparentSubscriptionID` | item | "will be recorded"; the show's rule wins |

- A broken row is dropped alone (LT:291-294). An error of the whole request is only logged: the user sees an empty guide (LT:320-322). **An empty guide is therefore not proof of an empty server.**
- `GET /{provider}/hubs/discover` gives the "on now" rows: `Hub[]{key,title,Metadata[]}`, per item the same fields as above plus `Image[]` (`coverPoster`, `coverArt`, `background`) (LT:349-451).

### 2.4 Tune

`POST /livetv/dvrs/{dvr key}/channels/{channel key}/tune?X-Plex-Session-Identifier={random}`, no body (LT:26-39, 549-552). Plezy sends the identifier as a **query** parameter, our flow as a header.

- Waits up to 30 s for the user, 3 min on the wire. Repeats once after a broken connection, never after a timeout (that would take a second tuner). An answer arriving too late is released by a `stopped` timeline (LT:26-39, 1033-1041).
- HTTP >= 400 = failed. A `status` in the container other than 0 or 200 = failed, `message` is the reason (LT:559-567). So PMS can say "failed" inside an HTTP 200.
- Required: `MediaSubscription[0].MediaGrabOperation[0].Metadata` (object or list) with **`key`**, the session path `/livetv/sessions/{id}`. Missing `key` = failed (LT:569-645).
- Read if there: `ratingKey` (used in the timeline), `duration`, `Media[0].beginsAt`, `Media[0].Part[0].id` and `Stream[]` (bitmap subtitles for burning), `TranscodeSession` on the container or item.
- Numbers may be strings here; Plezy converts them (PC:2824-2853).

### 2.5 Play

1. `GET /video/:/transcode/universal/decision` with `path={session path}`, `mediaIndex=0`, `partIndex=0`, `protocol=hls`, **`directPlay=0`**, `directStream=1`, `directStreamAudio=1`, `copyts=0`, `subtitles=none|burn`, `session={own id}`, `X-Plex-Session-Identifier={the tune's id}`, platform and profile `Generic`, target `hls/mpegts` with `h264,hevc,mpeg2video`. Only HTTP 200 is checked (LT:735-812).
2. `GET .../start.m3u8` with the same parameters.

`session` differs from `X-Plex-Session-Identifier`. Our flow notes that another session id gives no picture, but it sends both with one value, so it has not separated the two. The rule that fits both observations is "the **session identifier** must be the tune's" (*inferred*; check T-03).

### 2.6 Heartbeat

`GET /:/timeline?ratingKey&key={session path}&state&hasMDE=1&time&duration&playbackTime&X-Plex-Session-Identifier` (LT:94-125).

- First after 3 s, then every 10 s (VP:6-25). Measured (Plezy): `time=0` right after the start makes the server begin a second conversion with offset -1, which answers 404.
- `time` is wall-clock time since the start in ms, not a position in the programme. Measured (Plezy): `time > duration` gives **400**; the client raises `duration` (LT:1108-1110).
- The answer carries up to two windows (LT:130-167):
  - `CaptureBuffer.TranscodeSession`: what the tuner has recorded;
  - top-level `TranscodeSession`: the running conversion; its `timeStamp` is the clock time of stream position 0.
  - Only a top-level one: it is the capture window.
- Fields: `timeStamp` (epoch s, may have decimals), `minOffsetAvailable`, `maxOffsetAvailable` (s). All three or no seeking (livetv_capture_buffer.dart:29-35). The window may appear only with a later heartbeat.

### 2.7 Seek, stop, recover

- Seek: clamp to `timeStamp + min ... timeStamp + max`; `offset = target - round(timeStamp)` in seconds; new decision and `start.m3u8` with `offset`, same `session`, same identifier (VP:447-475).
- Back to live: the same without `offset`, or to the end of the window.
- Stop: one timeline with `state=stopped`. That releases the tuner; no `DELETE`, no `/stop` (LT:1123-1132). Our flow uses `DELETE /media/grabbers/operations/{id}`. Both should work.
- Recover: tune again, first as before, then `directStream=0`, then also `directStreamAudio=0` (VP:249-259).

### 2.8 Recordings

Vocabulary: a **subscription** is the rule (type 2 series, 4 episode), a **grab operation** is one recording.

| Step | Request | Essentials |
|---|---|---|
| Template | `GET /media/subscriptions/template?guid={programme guid}` (LT:455) | `SubscriptionTemplate[].MediaSubscription[]{type,title,selected,parameters,targetLibrarySectionID,targetSectionLocationID,Setting[]}`. Empty = "cannot be recorded" |
| Settings | in the template | `Setting[]{id,label,summary,type bool/int/text,default,value,hidden,advanced,group,enumValues}`; `enumValues` is `value:label` joined by a pipe, labels percent-encoded |
| Create | `POST /media/subscriptions?{parameters}&targetLibrarySectionID&targetSectionLocationID&type&prefs[{id}]={value}` (LT:74-88, 470) | `parameters` goes back **unchanged** (it is already encoded: `hints[guid]=...`); every setting is sent, hidden ones too; no body. Changing the library drops the location (media_subscription.dart:235-258) |
| Conflict | same | 409 = already planned, 403 = not allowed (record_options_sheet.dart:248-249) |
| Rules | `GET /media/subscriptions?includeGrabs=1&includeStorage=1` (LT:462) | `key`, `type`, `title`, `Setting[]`, `MediaGrabOperation[]` |
| Edit | `PUT /media/subscriptions/{id}?prefs[{id}]={value}` (LT:483) | answer: the rule |
| Delete rule | `DELETE /media/subscriptions/{id}` (LT:492) | 2xx |
| Apply rules now | `POST /media/subscriptions/process` (LT:498) | 2xx |
| Planned | `GET /media/subscriptions/scheduled` (LT:502) | `MediaGrabOperation[]{id,key,mediaSubscriptionID,status,percent,Metadata}`. Active, finished and failed ones hold `Video` instead of `Metadata` (measured, media_grab_operation.dart:10-13) |
| Cancel one | `DELETE /media/grabbers/operations/{id}` (LT:509-513) | 2xx |
| Rule of a programme | `GET /media/providers/{numeric provider id}/media/subscriptions/mapping/{ratingKeys}?includeStorage=1` (LT:534) | measured: the form with the identifier is 404; rows have `id`, not `key` |
| Reload guide | `POST /livetv/dvrs/{id}/reloadGuide` (LT:197) | 2xx |

`status`: nothing, `scheduled`, `grabbing`, `recording` count as planned (guide_tab.dart); `grabbing` shows as running, `error` as failed (recordings_tab.dart:342-344).

A finished recording is an ordinary library item on Plex. Plezy has no "recordings" list for Plex beyond the operations.

### 2.9 What stays unknown

- What a real guide row contains beyond the fields above, and whether PMS limits a grid request without `type`. Plezy's test data is modelled on user captures, not a schema.
- Whether an XMLTV guide gives `plex://` guids. If not, templates need another `guid` form.
- Whether recording needs Plex Pass on the server or the account for each of these routes.

---

## 3. Answers that Plezy treats specially or that break it

### 3.1 Types and shapes

| Answer | Consequence | Evidence |
|---|---|---|
| No `MediaContainer`, or XML although JSON was asked | read as empty list or "not found" | PC:897-902 |
| `Metadata`, `Directory` as a single object | type error, whole page fails. Always send lists | PC:946-1002 |
| `OnDeck.Metadata` as a list | type error, detail page fails. It must be **one object** (= MET-14) | PC:1298-1307 |
| `SearchResult[].Metadata` as a list | result not used; it is one object per result | PC:1625-1647 |
| Search results of other types than `movie`, `show`, `artist`, `album`, `track` (episodes, collections) | silently dropped | PC:1632-1634 |
| One broken row in a library page | whole page fails | PC:943-955 |
| One broken row in a hub, guide, activity list | only that row is missing | PM:260-271; LT:291-294 |
| A text field as number (`title`, `key`, `guid`, `thumb`, `studio`, `contentRating`, `summary`) | type error, see the rows above | PMg:91-165 |
| A number as string (`year`, `duration`, `index`, `viewOffset`, ids) | accepted | json_utils.dart:5-39 |
| `ratingKey`, `parentRatingKey`, `grandparentRatingKey` as number or string | accepted | PMg:93, 117-121 |
| Playlist `smart` as `1` or `"1"` | type error, playlist page fails. **Must be JSON `true`/`false`** | PMg:65 |
| `Role[]` without `tag`; `Role`, `Media`, `Rating` as objects | type error | PMg:130-138 |
| Filter schema `active` as `1` | the active type is not recognised, the first type with fields is used instead | PC:4263-4300 |
| Live channel `key` as number | all channels of the provider missing | livetv_channel.dart:8-14; LT:243-249 |
| Audio or subtitle `Stream` without a numeric `id` | this track is missing, playback works | file_info_parser.dart:146-175 |
| `Chapter` without `id`; `Marker` without `id`, `type`, start or end | dropped | PM:1505, 1531 |
| Play queue without numeric `playQueueID` or `playQueueVersion` | error; next/previous by a fallback | PQ:33-37 |
| Websocket `state` as `"5"`, other `identifier` | entry ignored, no refresh | WS:52-78 |

### 3.2 Missing values

| Answer | Consequence | Evidence |
|---|---|---|
| Total missing in header and body | guessed: at most one more item; scrolling stops early or runs a page too far | PC:1021-1035 |
| A `Part` without `Stream`, `exists` or `accessible` | the row counts as incomplete and is fetched again before playing | PC:2093-2102 |
| `exists` or `accessible` false | version or part is skipped, else the next one is taken | PM:1319-1378 |
| `Part.key` missing | "nothing to play" | PPM:85-91 |
| `transcoderVideo` missing | taken as "can transcode" | PC:2873-2889 |
| `allowMediaDeletion` missing | taken as off; delete is hidden | PC:2240-2296 |
| `librarySectionID` missing on rows | taken from the container, hub or library | PC:917-933 |
| `librarySectionID` missing in search results | hidden libraries cannot be filtered out | PC:1625-1647 |
| `/media/providers` fails or lists no library | `/library/sections` | PC:779-786 |
| Feature `promoted` or `continuewatching` missing | `/hubs`, `/hubs?identifier=...` | PC:2580, 1657 |
| Empty hub | not shown | PC:183-246 |
| `Meta` missing with `includeMeta=1` | older `/filters` list, fewer operators | PC:4214-4222 |
| Empty BIF, or wrong first bytes | no previews, no error | PC:1812-1822; bif_thumbnail_service.dart:26-30 |
| Decision without `Media[0].container` | counts as "container not honoured": retry, then direct play | PC:2915-2972, 3081-3108 |

### 3.3 Status codes

| Answer | Consequence | Evidence |
|---|---|---|
| 401 on `GET /` | "sign in again"; also for an expired token | PC:1076 |
| 403 on `GET /` | "no access", not offline | PC:1077 |
| 5xx or no connection | next address, after checking `/identity` there; 4xx never changes the address | failover_http_client.dart:174-193 |
| 404 on a detail | "item gone" (null); 401, 403, 5xx are errors | PC:3503-3520 |
| **204 instead of 200** on `PUT /library/parts`, `DELETE /playlists/{id}`, playlist and collection items, `DELETE` collection or item, subtitle download, metadata edit | counted as **failed** although done; a burn is then not started | PC:1345-1354, 2974-3002; PL:122-178; CO:284-350 |
| 2xx other than 200 on timeline, scrobble, rate, recordings | fine | PC:2151-2217 |
| 400 on a playlist/collection page above 120 | avoided by asking for 120 at most | CO:73-76 |
| `terminationCode` in a timeline answer | playback stops, reports stop; ignored on `stopped` | PC:2198-2215 |
| Any decision code >= 2000 | failed, also if `generalDecisionCode` is 1000/1001 | PC:3318-3352 |
| 403 on recordings | "administrator needed" | livetv_recording_actions.dart:44 |

### 3.4 Real-server behaviour the client works around (measured by Plezy)

| Behaviour of PMS | Evidence |
|---|---|
| `X-Plex-Container-Size=0` alone is ignored: the whole section comes. With `Start=0` it is empty (fits LIB-08, limits LIB-07) | PC:4208-4211 |
| `/allLeaves` on a **season** is empty; `/grandchildren` works on show and season | PC:1777-1779 |
| `directPlay=1` is answered "direct play OK" **whatever** bitrate limit is sent | PC:3911-3915 |
| `directPlay=1` together with `subtitles=burn` is 400 | PC:3153-3158 |
| `subtitleStreamID` in a decision is ignored; the stored selection is burned | PC:3188-3196 |
| Platform `Flutter`, `MacOSX`, `Mac`, `Linux` gives 400 at the decision; `Generic` works and has no targets of its own | PC:3297-3303 |
| A start with `offset` followed by a read of segment 0 can leave a segment request hanging | PC:2906-2914 |
| `/library/streams/{id}.{ext}` of an embedded stream is 501 | PC:4085-4087 |
| Watched is set only when one session crosses the threshold (section 4, watched) | PC:4792-4805 |
| `DELETE /library/metadata/{id}` deletes although `allowMediaDeletion` is off | PC:2240-2296 |
| A continuous queue can leave out an episode without a date and select another one without saying so | PQ:106-196 |
| HEVC encoded by the server into MPEG-TS is rejected by mpv (its parameter sets change between slices) | PC:111-115 |
| The filter `file` works for films and episodes, 500 for shows | PC:4329-4346 |

---

## 4. Where the two worlds differ and the bridge must decide

| Topic | Plex | Jellyfin | Recommendation |
|---|---|---|---|
| Ids | numbers as text in `ratingKey`; `key` is a path; apps keep both for long | GUIDs derived from mediastorm ids (ids.go) | Own persistent table of small integers -> the same references as ids.go; never reuse a number. Clients accept other text, but Plex apps do arithmetic and path building on numbers (LIB-15) |
| `key` of a row | a show's `key` ends in `/children`; a hub, folder, filter value has its own `key` that is called as is | the client builds paths from ids | Every `key` we send must be a route that works, with paging |
| Versions | `Media[]` with its own `id`, `Part[]` inside; `mediaIndex` counts | `MediaSources[]` with string ids | One `Media` per mediastorm version, one `Part`; freeze order and ids for the session (MET-07) |
| Parts | several files of one film | `PartCount`, `/AdditionalParts` | Always one part |
| Streams | `id` unique on the server; `selected` stored there | index inside the file | Derive the id from part and index; keep it stable when the release changes |
| Track choice | stored on the server by `PUT /library/parts`, applies to the next decision | sent with every request | Write the `PUT` into trackmemory.go, so both bridges remember the same choice |
| Files that may not exist yet | `exists`/`accessible` are required | not asked | Always `true`, except after a confirmed failure (MET-03) |
| Time | ms for `duration`, `viewOffset`, timeline; **s** for `addedAt`, `beginsAt`, `offset`, `timeStamp` | ticks of 100 ns, ISO dates | One conversion function per direction; test `offset` (s) against `viewOffset` (ms) |
| Progress | one call for start, progress and stop; position of a `playing` report is stored | three calls | Map `state` to the bridge's three reports, remember the session by `X-Plex-Session-Identifier` |
| Watched | PMS: set when a session goes from below to above `LibraryVideoPlayedThreshold` (90). Jellyfin: position at stop | `UserData.Played`, `PlayCount` | Publish the setting as 90 and use mediastorm's rule; a single `stopped` above 90 % may mark too: harmless, because clients then also send `scrobble`, if we count one view per session |
| Watched for shows | `leafCount`, `viewedLeafCount`; no flag | `Played`, `UnplayedItemCount` | Send both numbers or none (LIB-19) |
| Continue Watching / Next Up | one row, mixed; next episode appears in it | two rows | Merge both lists, one entry per show, unfinished first; order by last activity |
| Remove from the row | own action; progress stays | none | Use mediastorm's hide flag, clear it at the next playback |
| Home | the server decides rows, order, names | the client decides | Build hubs from the same shelves the bridge has; fixed `hubIdentifier` per shelf |
| Favourites | none; ratings and the Discover watchlist | heart | Offer the watchlist as a collection or playlist; do **not** map stars to it |
| Rating | 0-10, -1 clears | thumbs | Store it if mediastorm gets a field; until then answer 200 and return the value only if stored |
| Lists | playlists (own order, duplicates, item ids) and collections (per library) | same | Custom lists -> playlists; give each entry its own `playlistItemID`; curated lists -> collections |
| Library of an item | exactly one `librarySectionID` | several parents | One film section, one show section as home of every title; shelves as hubs |
| Search | typed results, one object each, with score | flat list | Serve `/library/search` and `/hubs/search` from one search |
| External ids | `Guid[]` (`tmdb://1`) and `guid` (`plex://`) | `ProviderIds` | Send `Guid[]` always; `guid` in an own scheme, never an invented `plex://` (MET-18) |
| Previews | BIF per part | tile images | Write the BIF from the same frames; nothing there = 404 and no `indexes` |
| Intro, credits | `Marker` inside the item, ms | own request | Fill only for `includeMarkers=1`; take cached results, do not wait |
| Queue | the server keeps it; needed for next episode | the client keeps it | Implement `/playQueues`; keep them for hours, also after a restart |
| Live: programme | `Metadata` with several `Media` = airings | one item per airing | Group repeats only if easy; one `Media` each is valid |
| Live: time shift | window with offsets | none in Plezy | Report what mediastorm's live buffer really holds; without a buffer leave out the three fields |
| Live: catch-up | no such idea | bridge plays a past programme (livetv_catchup.go) | Leave it out of the first version; a past programme could later be an ordinary item |
| Recording settings | form generated from `Setting[]`, text values | fixed fields | Template with few settings (paddings, new only, keep); ignore unknown `prefs` |
| Recording target | library section and folder | none | One section "Recordings", its location fixed |
| Finished recordings | items of a library | `/LiveTv/Recordings` | A section of its own, titles as videos |
| Profiles | Plex Home users with a plex.tv token each | separate users | With a token of our own: one per profile. Official apps need the plex.tv way; see `PLEX_TV_AND_AUTH.md` |
| Change messages | per item, sequence of states | list of ids | One entry with `state` 5 per change, `type` -1 for removal |
| Remote end | code and text in the timeline answer | socket command | Map "stop stream" of the dashboard to `terminationCode` (Plezy names 2006 for an admin stop) |
| Permission to delete | server switch + owner | per item | Leave `allowMediaDeletion` out |

---

## 5. Missing in plexlab

**Measured since (2026-12-16, our reference 1.43.6, unclaimed)**: section 5 is the list as it was written. Now covered by plexlab flows: T-01, T-02, T-08 in part, T-09, T-11 to T-14, T-16, T-21, T-23 to T-29, T-30. Results that correct this file or the requirements: the tune identifier must be reused and `session` is free (T-03); time > duration is 400 (T-06); `/lineups/dvr/channels` is empty without an account (T-07); `DELETE` of a playlist is 204, of a collection 200 (T-10, LIB-32 is right); a lone report at 95 % does not mark watched (T-11); `directPlay=1` wins over a bitrate limit and over `subtitles=burn` (T-18, T-19); `/library/search` has no `librarySectionID` (T-09); an unreachable external address in the photo route is 404 (T-34, a reachable one is untested); every recording route is 401 without an account (X-01 to X-03). The idea of claiming the reference on the stand-in is dropped: that would bypass its account check.

All of these hold for a real PMS as far as the source tells; where it rests on Plezy's measurement only, the column says "measure": run it against the reference server first and take its answer as truth. Order = value for a bridge.

### 5.1 Testable without an account

**First: these decide whether clients work**

| # | Request | Assert | Why |
|---|---|---|---|
| T-01 | `POST /:/timeline`, live `GET` with the session path after tuning | 200; `CaptureBuffer.TranscodeSession` (or the top-level one) has `timeStamp`, `minOffsetAvailable`, `maxOffsetAvailable`; `max` grows over 3 heartbeats | no time shift, tuner is dropped |
| T-02 | live `start.m3u8?offset=` 20 s before the end of the window | the picture shows that second (the tuner's clock makes it exact) | seeking shows the wrong moment |
| T-03 | live conversion with `session` different from `X-Plex-Session-Identifier`, the latter from the tune; then the reverse | first has a picture, second has none (measure) | Plezy does the first; settles our flow's comment |
| T-04 | live timeline `state=stopped` | session gone from `/livetv/sessions`, tuner free: tuning as many channels as there are tuners works again | tuners leak |
| T-05 | tune with the identifier as query parameter; unknown channel | works as with the header; failure by status or by `status`/`message` in the body (measure) | client waits or shows no reason |
| T-06 | live timeline with `time > duration` | 400 (measure) | decides whether a bridge may be more tolerant |
| T-07 | `GET /{provider}/lineups/dvr/channels` | `Channel[]`; `key` is a JSON string and equals the key tuned with and `channelKey` of the mapping | channel list empty |
| T-08 | `GET /media/providers`, guide entry | Feature `grid` with `key`; numeric `id`; `GET {key}?endsAt%3E=&beginsAt%3C=` is 200 with a container, even if empty | no guide at all |
| T-09 | `/library/search?query=sintel&limit=10&searchTypes=movies,tv` | `SearchResult[]` each with **one** `Metadata` object, `librarySectionID`; nothing for nonsense | search empty in current apps |
| T-10 | `PUT /library/parts`, `DELETE /playlists/{id}`, `DELETE` playlist item, collection, collection item | record the exact status: 200 or 204 (measure) | Plezy takes 204 as failure, LIB-32 says 204 |
| T-11 | watched rule: one session reports 50 % then 95 %; another only 95 %, `stopped` 95 % | first: `viewCount` 1; second: unchanged and no `viewOffset` (measure) | double or missing watched marks; closes SES-22 |
| T-12 | `/:/prefs` | `Setting` `LibraryVideoPlayedThreshold` with a value | threshold of the client |
| T-13 | `/library/metadata/{show and season}/grandchildren`; `/allLeaves` on a season | episodes for both; `/allLeaves` on a season as measured | series downloads and next episode |
| T-14 | `/library/metadata/{show}?includeOnDeck=1` after an episode was started | `OnDeck.Metadata` is an object in JSON, the right episode | detail page fails |
| T-15 | `POST /playQueues` with `continuous=1` and `key=` of episode 3; `shuffle=1`; `GET /playQueues/{id}?center=&window=` | `key` is the selected item; shuffled queue holds each episode once; ids numeric, `playQueueItemID` stable | wrong episode starts |
| T-16 | websocket `/:/websockets/notifications?X-Plex-Token=` while scrobbling and refreshing an item | `NotificationContainer` `timeline` with `identifier`, `itemID`, `sectionID`, integer `state` ending at 5; `playing` messages for a running session | lists never refresh |

**Second: single features**

| # | Request | Assert | Why |
|---|---|---|---|
| T-17 | HLS decision with target `mp4`, then `mpegts` | `Media[0].container` names the one asked for; first segments are that | wrong demuxer |
| T-18 | decision `directPlay=1&subtitles=burn` | 400 (measure) | bridge should not answer "direct" |
| T-19 | decision `directPlay=1` with a 1 Mbps limit on a larger file | code 1000 or 1001 (measure, two sources disagree: PLY-12) | original plays despite a limit, or the reverse |
| T-20 | decision with `subtitleStreamID` of a track that is not selected | it is ignored (measure) | wrong subtitle in the picture |
| T-21 | external subtitle: `{Stream.key}.srt?encoding=utf-8` | 200, valid, UTF-8; embedded streams have no `key` and are 501 | no subtitles |
| T-22 | `/library/parts/{id}/indexes/sd` | BIF signature and frame count if `Part.indexes` is there; else 404 or empty | seek previews |
| T-23 | `.../all?includeMeta=1`, Start=0, Size=0; with Size=0 alone | `Meta.Type`, one with `active` true, `FieldType[].Operator`; alone: whole section (measure) | filters empty |
| T-24 | filter operators `year>>=`, `year<<=`, `genre!=`, `title=`, `unwatched=1`; `type=4` | exact sets of titles of the lab library | filtered lists wrong |
| T-25 | `/firstCharacter` | sum = total, order = list by `titleSort`; `size` is text or number (record) | jump bar off |
| T-26 | playlists: create from `uri`, add, duplicate, `move?after=0`, `move?after={id}`, remove, delete | order; `playlistItemID` unique and stable; `smart` is a JSON boolean; `leafCount`, `duration` | playlist page fails |
| T-27 | collections: create, add, remove, `/children` page 120 and 121, delete | items; 121 is 200 or 400 (measure) | large collections fail |
| T-28 | `/:/rate` 7, then -1 | `userRating` 7, then missing | stars do not stick |
| T-29 | `PUT /actions/removeFromContinueWatching` | gone from `/hubs/continueWatching`; `viewOffset` still there; back after new progress | row cannot be cleaned, progress lost |
| T-30 | finish episode 1 | Continue Watching shows episode 2, once per show | next episode missing |
| T-31 | `/library/metadata/{id}?includeGuids=1`; `/library/all?guid=imdb://...&type=1` | `Guid[].id` forms; exact match; unknown = empty | Trakt and Discover features |
| T-32 | `/library/metadata/{id}/extras` and `/hubs/metadata/{id}/related` | 200 with lists; needs a local trailer file in the lab library | detail page gaps |
| T-33 | `/library/people/{id}/media`, `searchTypes=people` | `Directory` with `type=tag`, `tagType`, `id`; titles paged | cast pages |
| T-34 | `/photo/:/transcode` with `minSize=0&upscale=0`; with an `http://` address as `url` | fits inside, never enlarged; external picture loads or the refusal's status (record; compare IMG-05) | logos cropped, pictures missing |
| T-35 | the lab's title with two versions (already there), and a new one in two files | `Media` ids stable; `mediaIndex=1` plays the second; parts have durations | wrong version |
| T-36 | transcode `ping` for 3 min without reading; without `ping` | alive; gone (record when) | pause kills playback |
| T-37 | `/library/sections/{id}/categories`, `/folder` | lists with `key` that open | two tabs empty |
| T-38 | token only in the query, no headers, for decision, start, part, photo, websocket | all 200 | players send no headers |
| T-39 | terminate a session by `/status/sessions/terminate` | next timeline has `terminationCode` and `terminationText`; *may need Plex Pass* | endless buffering |

### 5.2 Needs an account

The stand-in for plex.tv in the lab (`fakeplextv`) covers sign-in, resources, home users and switching. It cannot deliver what Plex's cloud computes.

| # | Request | Assert | Possible with |
|---|---|---|---|
| A-01 | `/{provider}/grid` with a window | per channel `Metadata[].Media[]{beginsAt,endsAt,channelIdentifier}`; `channelIdentifier` equals the channel's `key` or `identifier`; several airings in one item; running programmes (`onAir`) | try a claimed server on the stand-in first: an XMLTV guide may fill there; else a real account |
| A-02 | `/{provider}/hubs/discover` | hubs with tunable items | same |
| A-03 | `/home/users`, `/switch` with right and wrong PIN | `authToken`; the new token sees its own progress | stand-in |
| A-04 | `/library/metadata/{id}/matches`, `/match` | results from Plex's metadata | real account or cloud |
| A-05 | subtitle search and download | `Stream[]`, then a new stream with `key` | real account |
| A-06 | `tagKey` -> Discover person; favourite channels | cloud answers | real account |

### 5.3 Needs Plex Pass (or probably)

| # | Request | Assert |
|---|---|---|
| X-01 | `/media/subscriptions/template?guid=` | `MediaSubscription[]` type 2 and 4, `parameters`, `Setting[]` |
| X-02 | create, list, edit, delete a rule; 2nd creation | rule `key`; grid shows `subscriptionID`; 409 |
| X-03 | `/scheduled`, running recording, cancel | `Metadata` against `Video`; statuses |
| X-04 | mapping by numeric and by text provider id | 200 against 404 |
| X-05 | `includeMarkers=1` after detection | `Marker[]` with ids; `enableCreditsMarkerGeneration` |

X-01 to X-04 also need a filled guide (A-01). Whether the unclaimed server already refuses them is worth one request each.

---

## 6. Against PLEX_CLIENT_REQUIREMENTS.md

| Id | There | Here |
|---|---|---|
| PLY-12 | a lower quality with `directPlay=1` must not be answered with direct play | Plezy measured PMS 1.43 doing exactly that. For a bridge keep PLY-12 (it is ether's fix for the Mac app); as a claim about PMS it is doubtful: T-19 |
| SES-22 | watched at 90 % | refined: crossing inside one session, threshold from `/:/prefs`. T-11 |
| LIB-32 | playlist `DELETE` answers 204 | Plezy accepts only 200 there. One of them is wrong about PMS: T-10. Until then answer 200 |
| SES-19 | position past the duration is no error | on a **live** session Plezy measured 400. T-06. A bridge stays tolerant |
| LTV-05 | times on `Media`, not on the item | Plezy takes both; `Media` is right, not contradicted |
| LTV-18 | `key` and `id` valid for tuning | Plezy uses `id` only if `key` is missing |
| LTV-04 | DVR list has the mapping | place matters: real server in `Device`, Plezy looks at `Dvr` and the container. Sending it at `Dvr` too is safe if the keys match |
| PLY-06 | `iPhone`, `Apple TV` are refused | also `Flutter`, `MacOSX`, `Mac`, `Linux`; `Generic` is accepted |
| LIB-14 | `/allLeaves` for all episodes | not on a season (measured by Plezy); `/grandchildren` is needed as well |
| IMG-05 | external hosts refused by the photo route | Plezy sends external addresses through it and expects a picture (PC:4777). T-34 |
| LIB-07 | `X-Plex-Container-Size=0` returns no rows | only together with `Start=0` (measured by Plezy). T-23 |
| MET-14, LIB-08, IMG-13, PLY-40, SES-17, SES-18, HUB-17 | | confirmed by how Plezy reads them |
