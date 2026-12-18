"""Gives the test instance the lab's tuner as its live source.

Runs in the bridge container with the API address and a token. Only the settings' "live"
part is changed.
"""
import json, sys, time, urllib.request

API, TOKEN = sys.argv[1:3]
TUNER = "http://host.docker.internal:32900"


def call(method, path, body=None):
    req = urllib.request.Request(API + path, method=method, data=None if body is None else json.dumps(body).encode())
    req.add_header("Cookie", "strmr_admin_session=" + TOKEN)
    req.add_header("Authorization", "Bearer " + TOKEN)
    req.add_header("Content-Type", "application/json")
    raw = urllib.request.urlopen(req).read()
    return json.loads(raw) if raw.strip().startswith(b"{") else None


settings = call("GET", "/admin/api/settings")
live = settings["live"]
live.update(mode="m3u", playlistUrl=TUNER + "/playlist.m3u", timeshiftMinutes=30, maxStreams=0, sources=[], playlistSources=[])
live["epg"].update(enabled=True, xmltvUrl=TUNER + "/epg.xml", sources=[])
call("PUT", "/admin/api/settings", settings)
for path in ("/api/live/cache/clear", "/api/live/epg/refresh"):
    try:
        call("POST", path)
    except urllib.error.HTTPError as e:
        print(path, e.code)
time.sleep(5)
print("live source set")
