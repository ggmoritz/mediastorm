# plexlab

A lab that finds out whether a server behaves like a Plex Media Server, as seen by the official apps. It is the test bench for the Plex bridge of mediastorm. What official clients need, gathered from public sources in our own words: `docs/`.

The rule: **every check passes on the real Plex Media Server first.** Only then does a failure on the bridge mean anything. And every kind of check is tested itself: `faults` makes known mistakes on purpose, and the flows must notice them.

## What is in it

| Part | What it proves |
|---|---|
| `media` | Synthetic library. Every picture shows its second, every audio track has its own tone, so a test can see *what* plays |
| `pms` (Docker) | The reference: a real server, unclaimed, on `127.0.0.1:32500` |
| `flows` | Plays through what apps do as Plex Web, Android, Android TV and iOS: connect, browse, play, seek, tracks, subtitles, progress, queues, lists, filters, notifications, live TV, recordings; `phone` repeats the Android app's own requests |
| `faults` | A proxy with one mistake at a time; a fault the flows pass is a gap in the lab |
| `compare` | Same requests to two servers, reports differences in structure |
| `record` | Proxy that writes down what an app really sends, without tokens |
| `web/` | The official Plex Web app in a real browser, also signed in to the stand-in over `plex.direct` TLS, as one person or as several at once |
| `plextv` | Offline stand-in for plex.tv: sign-in, server list, home users, certificates |
| `tuner` | Simulated network tuner: four channels that show the present, two tuners, XMLTV guide |
| `phone`, `tv` (Docker) | Android 14 phone and Google TV emulators with Play Store |
| `screen` | Shows an emulator in the browser, for signing in by hand. Local only |

## Set up once

```
go build -o bin/plexlab.exe ./cmd/plexlab
./bin/plexlab.exe media
docker compose up -d pms
./bin/plexlab.exe tuner                  # keep running
./bin/plexlab.exe pms-setup -tuner http://host.docker.internal:32900
cd web && npm ci
docker compose --profile android run --rm phone setup.sh   # about 10 GB
```

Needs Go, Node, ffmpeg, Edge, Docker with `/dev/kvm`. On Docker Desktop for Windows with an AMD processor that device is missing after a restart until `wsl -d docker-desktop -- modprobe kvm_amd` (Intel: `kvm_intel`).

## Run

```
./bin/plexlab.exe flows                          # reference
./bin/plexlab.exe flows -url http://127.0.0.1:PORT -app web -flow hls
./bin/plexlab.exe faults [-flow livetv]
./bin/plexlab.exe compare -url http://127.0.0.1:PORT -recordings lab/recordings/plexweb
go test ./...
cd web && npx playwright test                    # PLEXLAB_WEB=http://... for another server
docker compose --profile android up -d phone     # one emulator at a time
./bin/plexlab.exe screen -device phone           # http://127.0.0.1:32800
```

The live TV flow needs `tuner` running; without it, it is skipped, not passed. If the server started before the tuner, run `pms-setup -tuner` again to wake it.

`web/livetv-rewind.spec.mjs` (watching live TV from the programme's start, then going live, and back) needs channels that keep a DVR window of their own, such as ARD and ZDF, and mediastorm's timeshift window on: point the bridge's playlist and guide at such a source first. `PLEXLAB_ROW` picks the guide's row.

A **claimed** server still lets local clients browse without a token, but answers 503 to playback. Give the tools the owner's token through the environment; it stays out of command lines, files and recordings (Git Bash):

```
export PLEXLAB_TOKEN=$(docker exec plexlab-pms-1 sed -n 's/.*PlexOnlineToken="\([^"]*\)".*/\1/p' "/config/Library/Application Support/Plex Media Server/Preferences.xml")
```

## The bridge under test

mediastorm from this repository (`../..`, or `MEDIASTORM_SRC`), built inside its container (Git Bash, local ports only: 32703 API, 32701 Jellyfin, 32702 Plex):

```
docker compose --profile bridge up -d
sh bridge/setup.sh      # libraries, bridge on, titles and pictures from the reference
sh bridge/restart.sh    # after a code change: rebuild, wait, print the log if it fails
./bin/plexlab.exe flows -url http://127.0.0.1:32702 -app web -flow hls
```

Start `tuner` before `setup.sh`: the bridge gets its channels and guide from it.

Plex Web belongs to the reference, so the bridge is tested with the app from there:

```
cd web && PLEXLAB_WEB=http://127.0.0.1:32702 PLEXLAB_APP=http://127.0.0.1:32500 npx playwright test plexweb.spec.mjs
```

The bridge links itself to the stand-in for plex.tv, never to the real one: its container is pointed at `plextv` on the host. `link.sh` does what an owner does on the admin page (link, approve the PIN) and waits until the server is listed, present and has its plex.direct certificate; the owner and the managed child get the lab's profile, the friend none. Then Plex Web signs in to the stand-in, finds the bridge by the account and plays over TLS from the bridge itself:

```
./bin/plexlab.exe plextv                 # keep running
sh bridge/link.sh
cd web && PLEXLAB_LINKED=1 PLEXLAB_TLS_PORT=32702 PLEXLAB_WEB=http://127.0.0.1:32702 PLEXLAB_APP=http://127.0.0.1:32500 npx playwright test plextv.spec.mjs
```

The flows take a plex.tv token like the reference's owner token: `PLEXLAB_TOKEN` set to a user's `access` token of the server from `/_lab/state` of the stand-in.

### Own accounts beside it

`own.sh` turns on people's own accounts and links two of them, `labmum` and `labloner`, each with a profile of its own mediastorm account, on the ports 32420 and up. Then three signed-in Plex Webs play at once, each on the server of its account, and the servers must refuse each other's people:

```
sh bridge/own.sh                         # after link.sh
cd web && PLEXLAB_LINKED=1 PLEXLAB_WEB=http://127.0.0.1:32702 PLEXLAB_APP=http://127.0.0.1:32500 npx playwright test own.spec.mjs
```

The stand-in has two Plex Homes (`labowner` with `labchild`, `labmum` with `labdad`), `labfriend`, who may use the owner's servers, and `labloner`. The owner may use mum's servers at plex.tv, which the bridge must refuse all the same.

To run a second lab beside this one, set `COMPOSE_PROJECT_NAME`; the ports are the same, so only one of them can be up.

State 2026-12-22: Plex Web passes against the main server and two servers of people's own accounts at once (`own.spec.mjs`, `plextv.spec.mjs`).

State 2026-12-17: every flow passes for all four apps, also with the child's plex.tv token; the 14 Plex Web tests pass, and so does Plex Web signed in to the stand-in, as owner and as child.

## Measured on the reference (1.43.6)

Things the documents disagree on or leave out:

- A live conversion needs the `X-Plex-Session-Identifier` of its tune request. With another one it starts but never has a segment. The `session` of the conversion is free.
- The part's own `/livetv/sessions/.../index.m3u8` is 404 for clients; live TV plays through the universal transcoder.
- Tuning an unknown channel answers 200 with `status: -1` and a `message`.
- A `stopped` timeline frees the tuner, but only after the session was played. Sessions that are left behind make the next tune hang.
- A timeline whose `time` is beyond `duration` is 400.
- `viewCount` rises only when one playback crosses `LibraryVideoPlayedThreshold`; a single report at 95 % does nothing.
- `DELETE` of a playlist is 204, of a playlist item, a collection and a collection item 200.
- Adding a title twice to a playlist is ignored (`leafCountAdded: 0`).
- `directPlay=1` with a bitrate limit still answers direct play; so does `subtitles=burn`.
- Next to a conversion every text subtitle is sent as ASS (`location="segments-subs"`), for every app and protocol; with `subtitles=auto` it may be drawn into the picture instead, if that is encoded anyway.
- `/library/metadata/{id}/userState` is 404; Plex Web asks for it all the same.
- `/allLeaves` is empty on a season, `/grandchildren` works on show and season.
- `X-Plex-Container-Size=0` gives no rows only together with `X-Plex-Container-Start=0`.
- `/library/search` results have no `librarySectionID`.
- `X-Forwarded-For` makes the server ask for a token, even from an allowed network.

## Recordings: where each form comes from

No real server answered a recording request here, so the `recording` flow is skipped on the reference and only shows that the bridge is consistent.

- **Measured:** 401 without Plex Pass, and what live TV uses of the same routes: the rule and the operation of a running session, `inprogress`.
- **From Plex's API document:** the template with its `parameters` and `Setting`s, the hint as `Video` or `Directory`, the `status` values, `includeGrabs`, `Metadata` as one object in an operation, 400, 403, 404 and 409, and that deleting a rule cancels what it has scheduled.
- **From what Plezy sends and reads:** `targetLibrarySectionID` and `prefs[...]` next to the unchanged `parameters`, the mapping route with the provider's number, cancelling through the operation's `key`, `subscriptionID` and `grandparentSubscriptionID` in the guide, `timeline` events for a changed library.
- **From Plex Web's code:** its record button needs a `subscribe` feature of the guide's provider.
- **Guessed:** a film's template (type 1, "This Movie"), only planned airings under `scheduled` and only running ones under `operations`, `subscriptionType`, the key and flavour of the `subscribe` feature, `percent`, 404 for a programme that is over.

## What it cannot prove

- Without Plex Pass the reference has an **empty guide** and answers **401 to every recording request**, unclaimed and with a free account alike (measured 2026-12-16, also with the owner's token). The reference's guide and recordings are untested; ours are only checked against documents and apps' code. That our XMLTV file is at fault is unlikely, two forms were tried, but only Plex Pass would show it.
- The official phone app is installed in the emulator and waits for a sign-in. The TV app crashes in the emulator and needs a real device.
- `plextv` follows public behaviour; nobody has compared it with the real plex.tv.
- HDR, Dolby Vision, passthrough, and TV sets (Samsung, LG, Roku, Apple TV) need real devices.

## Rules

- Never claim or ask for certificates in a loop; plex.tv limits both.
- ether and Plezy are GPL-3.0: read for facts, never copy code or fixtures.
- Files of Plex Web or the Android app never go into this repository or into recordings.
