"""Gives the test instance's titles the reference server's details.

mediastorm gets them from TMDB, which needs a key the lab has not. Runs in the
bridge container; prints SQL and puts the pictures where mediastorm's image
proxy caches what it fetched. Nothing copied here belongs in the repository.
"""
import hashlib, json, os, subprocess, sys, urllib.request

PMS, TOKEN = "http://pms:32400", os.environ.get("PLEXLAB_TOKEN", "")
CACHE = "/data-dir/cache/images"
WIDTHS = [0, 240, 480, 780, 1280, 1920]  # what plexbridge asks for


def get(path, accept="application/json"):
    req = urllib.request.Request(PMS + path, headers={"Accept": accept, "X-Plex-Token": TOKEN})
    return urllib.request.urlopen(req).read()


def items(path):
    return json.loads(get(path))["MediaContainer"].get("Metadata", [])


def picture(path, kind):
    if not path:
        return None
    name = hashlib.sha256(path.encode()).hexdigest()[:24]
    url = "https://image.tmdb.org/t/p/w780/%s.jpg" % name
    data = get(path, "image/*")
    for width in WIDTHS:
        out = "%s/%s.jpg" % (CACHE, hashlib.sha256(("%s|%d|80" % (url, width)).encode()).hexdigest()[:32])
        if not os.path.exists(out):
            scale = ["-vf", "scale='min(%d,iw)':-2" % width] if width else []
            subprocess.run(["ffmpeg", "-v", "fatal", "-y", "-i", "-", *scale, "-q:v", "3", out], input=data, check=True)
    return {"url": url, "type": kind, "width": 780, "height": 1170 if kind == "poster" else 439}


def quote(s):
    return "'" + s.replace("'", "''") + "'"


os.makedirs(CACHE, exist_ok=True)
for section in json.loads(get("/library/sections"))["MediaContainer"]["Directory"]:
    for it in items("/library/sections/%s/all" % section["key"]):
        m = items("/library/metadata/%s" % it["ratingKey"])[0]
        ids = dict(g["id"].split("://") for g in m.get("Guid", []))
        series = m["type"] == "show"
        title = {
            "id": "tmdb:%s:%s" % ("tv" if series else "movie", ids["tmdb"]) if "tmdb" in ids else "lab:" + m["title"],
            "name": m["title"], "overview": m.get("summary", ""), "year": m.get("year", 0), "language": "eng",
            "mediaType": "series" if series else "movie", "imdbId": ids.get("imdb", ""),
            "tmdbId": int(ids.get("tmdb", 0)), "tvdbId": int(ids.get("tvdb", 0)),
            "certification": m.get("contentRating", ""), "releaseDate": m.get("originallyAvailableAt", ""),
            "genres": [g["tag"] for g in m.get("Genre", [])],
            "poster": picture(m.get("thumb"), "poster"), "backdrop": picture(m.get("art"), "backdrop"),
        }
        if m.get("audienceRating"):
            title["ratings"] = [{"source": "tmdb", "value": m["audienceRating"], "max": 10}]
        print("update local_media_items set match_status='manual', confidence=1, matched_title_id=%s, matched_media_type=%s, matched_name=%s, matched_year=%d, metadata=%s::jsonb where (detected_title ilike %s or file_path like %s) and library_type=%s;" % (
            quote(title["id"]), quote(title["mediaType"]), quote(title["name"]), title["year"], quote(json.dumps(title)), quote(m["title"]), quote("%{tmdb-" + ids.get("tmdb", "-") + "}%"), quote("show" if series else "movie")))
        print(title["name"], file=sys.stderr)
