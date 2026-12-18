package flows

import (
	"net/http"
	"os"
	"strconv"
	"time"

	"plexlab/internal/frame"
	"plexlab/internal/tree"
	"plexlab/internal/tuner"
)

func init() {
	register("livetv", "tune the lab's channels; the picture shows the present", livetv)
}

// anyTuner runs live TV against real channels (PLEXLAB_ANY_TUNER=1): any
// number of them, and segments are only loaded, since only the lab tuner
// draws its clock into the picture.
var anyTuner = os.Getenv("PLEXLAB_ANY_TUNER") != ""

// livetv needs "plexlab tuner" and a server that uses it.
func livetv(t *T) {
	dvr := t.Tree("LTV-dvrs", "/livetv/dvrs").First("Dvr")
	if dvr == nil {
		t.Skip("the server has no tuner")
	}
	dev := dvr.First("Device")
	t.Need("LTV-dvrs", dev != nil && dvr.Has("lineup") && dvr.Has("epgIdentifier"), "the DVR names its device, line-up and guide provider")
	if dev.Str("status") != "alive" {
		t.Skip("the lab's tuner is not running")
	}
	found := false
	for _, p := range t.Tree("LTV-provider", "/media/providers").Children["MediaProvider"] {
		if p.Str("identifier") == dvr.Str("epgIdentifier") {
			found = true
			t.Check("LTV-provider", p.Str("protocols") == "livetv", "the guide is a provider for live TV (%s)", p.Str("protocols"))
		}
	}
	t.Check("LTV-provider", found, "/media/providers lists the guide %s", dvr.Str("epgIdentifier"))

	maps := dev.Children["ChannelMapping"]
	t.Need("LTV-map", len(maps) == len(tuner.Channels) || anyTuner && len(maps) >= 3, "all %d channels are mapped (got %d)", len(tuner.Channels), len(maps))
	for i, m := range maps[:3] { // UHD by software takes too long for a live picture
		channel(t, dvr.Str("key"), m.Str("channelKey"), i+1)
	}
}

// channel tunes and watches one channel. Whatever happens it releases the
// tuner: with all tuners taken, the real server lets the next tune hang.
func channel(t *T, dvr, key string, n int) {
	s := t.Session()
	r, err := t.C.Do(t, http.MethodPost, "/livetv/dvrs/"+dvr+"/channels/"+key+"/tune", nil, map[string]string{"X-Plex-Session-Identifier": s})
	t.Need("LTV-tune", err == nil && r.Status == 200, "channel %d tunes (%v)", n, err)
	a, err := tree.Parse(r.Body)
	t.Need("LTV-tune", err == nil, "the tune answer parses (%v)", err)
	sub := a.First("MediaSubscription")
	t.Need("LTV-tune", sub != nil && sub.First("MediaGrabOperation") != nil, "channel %d is being received (%s)", n, a.Str("message"))
	// Plex Web gives up on a tune whose answer names no activity ("No activity").
	t.Check("LTV-tune", r.Header.Get("X-Plex-Activity") != "", "the tune answer names its activity (X-Plex-Activity)")
	op := sub.First("MediaGrabOperation")
	defer func() {
		r, err := t.C.Do(t, http.MethodDelete, "/media/grabbers/operations/"+op.Str("id"), nil, nil)
		t.Check("LTV-stop", err == nil && r.Status/100 == 2, "the channel can be released")
	}()
	items := op.Items()
	t.Need("LTV-tune", len(items) == 1 && items[0].Str("live") == "1", "the answer has the live item")
	media := items[0].First("Media")
	t.Need("LTV-tune", media != nil && media.First("Part") != nil && media.Has("videoCodec"), "the live item describes its stream")
	// The part's own playlist address is 404 on the real server too; apps
	// play the session through the universal transcoder.
	// X-Plex-Session-Identifier has to be the one of the tune request: with
	// another one the real server starts but never has a picture. The id of
	// the conversion itself is free.
	c := convert(t, items[0].Str("key"), "hls", map[string]string{"X-Plex-Session-Identifier": s})
	defer c.stop()
	vars, _, err := playlist(t, c.start)
	t.Need("LTV-play", err == nil && len(vars) == 1, "the live conversion starts (%v)", err)
	var segs []segment
	for wait := 0; wait < 20 && len(segs) < 3; wait++ { // has to be recorded first
		time.Sleep(time.Second)
		_, segs, err = playlist(t, vars[0])
	}
	if t.Check("LTV-play", err == nil && len(segs) > 2, "the live playlist grows without headers (%d segments, %v)", len(segs), err) {
		seg, err := bare(t, segs[len(segs)-1].url)
		t.Need("LTV-play", err == nil && seg.Status == 200, "the newest segment loads")
		if anyTuner {
			t.Check("LTV-play", len(seg.Body) > 1000, "the newest segment has data (%d bytes)", len(seg.Body))
			if n == 1 {
				timeshift(t, items[0], s, c.session)
			}
			return
		}
		img, err := frame.Decode(t, seg.Body, 0)
		if t.Check("LTV-play", err == nil, "the segment decodes (%v)", err) {
			now := tuner.SecondOfHour(time.Now())
			got, err := frame.Second(img)
			behind := (now - got + 3600) % 3600
			t.Check("LTV-live", err == nil && behind < 30, "channel %d is at most 30 s behind (shows %d at %d, %v)", n, got, now, err)
			first, err := bare(t, segs[0].url)
			t.Need("LTV-play", err == nil && first.Status == 200, "the oldest listed segment loads")
			img, err = frame.Decode(t, first.Body, 0)
			t.Need("LTV-play", err == nil, "the oldest segment decodes (%v)", err)
			start, err := frame.Second(img)
			moved := (got - start + 3600) % 3600
			t.Check("LTV-live", err == nil && moved > 0 && moved < 60, "the picture moves on (from %d to %d, %v)", start, got, err)
		}
	}
	if n == 1 {
		timeshift(t, items[0], s, c.session)
	}
}

// timeshift goes back in what the tuner has recorded so far.
// Like an app it starts the same conversion again with an offset.
func timeshift(t *T, item *tree.Node, session, conv string) {
	from, min, max := 0.0, 0.0, 0.0
	last := 0.0
	for i := 1; i <= 4; i++ {
		at := strconv.Itoa(i * 4000)
		r, err := t.C.Do(t, http.MethodGet, "/:/timeline", query("ratingKey", item.Str("ratingKey"), "key", item.Str("key"), "state", "playing", "time", at, "duration", "300000", "playbackTime", at, "hasMDE", "1"),
			map[string]string{"X-Plex-Session-Identifier": session})
		t.Need("LTV-window", err == nil && r.Status == 200, "a live timeline answers 200 (%s)", statusOf(r, err))
		a, err := tree.Parse(r.Body)
		t.Need("LTV-window", err == nil && a.First("CaptureBuffer") != nil && a.First("CaptureBuffer").First("TranscodeSession") != nil, "a live timeline says what is recorded")
		w := a.First("CaptureBuffer").First("TranscodeSession")
		from, _ = strconv.ParseFloat(w.Str("timeStamp"), 64)
		min, _ = strconv.ParseFloat(w.Str("minOffsetAvailable"), 64)
		max, _ = strconv.ParseFloat(w.Str("maxOffsetAvailable"), 64)
		t.Check("LTV-window", from > 1e9 && min >= 0 && max > last, "the recorded window grows (from %.0f, %.1f to %.1f, before %.1f)", from, min, max, last)
		last = max
		time.Sleep(4 * time.Second)
	}
	back := int(max) - 12
	t.Need("LTV-seek", back >= 2, "enough is recorded to go back (%.1f s)", max)
	c := convert(t, item.Str("key"), "hls", map[string]string{"X-Plex-Session-Identifier": session, "session": conv, "offset": strconv.Itoa(back)})
	vars, _, err := playlist(t, c.start)
	t.Need("LTV-seek", err == nil && len(vars) == 1, "a conversion in the past starts (%v)", err)
	var segs []segment
	for i := 0; i < 20 && len(segs) == 0; i++ {
		time.Sleep(time.Second)
		_, segs, err = playlist(t, vars[0])
	}
	t.Need("LTV-seek", err == nil && len(segs) > 0, "it has segments (%v)", err)
	seg, err := bare(t, segs[0].url)
	t.Need("LTV-seek", err == nil && seg.Status == 200, "its first segment loads")
	if anyTuner {
		return
	}
	img, err := frame.Decode(t, seg.Body, 0)
	t.Need("LTV-seek", err == nil, "its first segment decodes (%v)", err)
	got, err := frame.Second(img)
	want := tuner.SecondOfHour(time.Unix(int64(from)+int64(back), 0))
	off := (got-want+5400)%3600 - 1800
	t.Check("LTV-seek", err == nil && off >= -5 && off <= 5, "the picture is the chosen moment (want %d, got %d, %v)", want, got, err)
}
