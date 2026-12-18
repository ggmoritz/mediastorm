package flows

import (
	"net/url"
	"strconv"
	"time"

	"plexlab/internal/tree"
	"plexlab/internal/tuner"
)

func init() {
	register("guide", "read the channels and the programme guide of the lab's tuner", guide)
}

// guide needs "plexlab tuner" like livetv. A real server fills its guide only
// for owners with a Plex Pass, so there it is skipped.
func guide(t *T) {
	dvr := t.Tree("GDE-dvrs", "/livetv/dvrs").First("Dvr")
	if dvr == nil {
		t.Skip("the server has no tuner")
	}
	epg := "/" + dvr.Str("epgIdentifier")
	channels := t.Tree("GDE-channels", epg+"/lineups/dvr/channels").Children["Channel"]
	if len(channels) == 0 {
		t.Skip("the server keeps its guide to itself (no Plex Pass)")
	}
	tunable := map[string]bool{}
	for _, m := range dvr.First("Device").Children["ChannelMapping"] {
		tunable[m.Str("channelKey")] = true
	}
	t.Check("GDE-channels", len(channels) == len(tuner.Channels), "all %d channels are listed (got %d)", len(tuner.Channels), len(channels))
	for i, c := range channels {
		t.Check("GDE-channels", tunable[c.Str("key")] && c.Str("gridKey") != "", "channel %s can be tuned by its key", c.Str("title"))
		if i < len(tuner.Channels) {
			t.Check("GDE-channels", c.Str("title") == tuner.Channels[i].Name && c.Str("vcn") == tuner.Channels[i].Number, "channel %d has its name and number (%s, %s)", i+1, c.Str("title"), c.Str("vcn"))
		}
	}

	now := int(time.Now().Unix())
	span := func(from, to int, set ...string) []*tree.Node {
		q := query(set...)
		q.Set("endsAt>", strconv.Itoa(from))
		q.Set("beginsAt<", strconv.Itoa(to))
		return grid(t, epg, q)
	}
	on := map[string]int{}
	for _, p := range span(now, now+1) {
		m := p.First("Media")
		t.Check("GDE-now", m.Int("beginsAt") <= now && m.Int("endsAt") > now && m.Str("onAir") == "1", "%s is on now (%d to %d)", p.Str("title"), m.Int("beginsAt"), m.Int("endsAt"))
		on[m.Str("channelIdentifier")]++
	}
	for _, c := range channels {
		t.Check("GDE-now", on[c.Str("key")] == 1, "%s has one programme now (got %d)", c.Str("title"), on[c.Str("key")])
	}

	later := span(now, now+6*3600)
	t.Check("GDE-later", len(later) >= 4*12, "six hours of half-hour programmes are listed (got %d)", len(later))
	films, episodes := 0, 0
	for i, p := range later {
		m := p.First("Media")
		t.Check("GDE-later", m.Int("endsAt") > now && m.Int("beginsAt") <= now+6*3600, "the programme is in the window asked for")
		t.Check("GDE-later", i == 0 || later[i-1].First("Media").Int("beginsAt") <= m.Int("beginsAt"), "the programmes are in order")
		switch p.Str("type") {
		case "movie":
			films++
			t.Check("GDE-film", p.Str("title") == "Sintel" && p.Str("year") == "2010", "a film has its title and year (%s, %s)", p.Str("title"), p.Str("year"))
		case "episode":
			episodes++
			if p.Str("grandparentTitle") == "Laborserie" {
				t.Check("GDE-episode", p.Int("index") > 0 && p.Int("parentIndex") == 1 && p.Str("title") == "Folge "+p.Str("index"), "an episode has its name and numbers (%s, %s)", p.Str("title"), p.Str("index"))
			}
		}
	}
	t.Check("GDE-later", films > 0 && episodes > films, "films and episodes are told apart (%d, %d)", films, episodes)

	one := span(now, now+6*3600, "channelGridKey", channels[1].Str("gridKey"))
	t.Check("GDE-channel", len(one) >= 12, "one channel's programmes are listed (got %d)", len(one))
	for _, p := range one {
		t.Check("GDE-channel", p.First("Media").Str("channelIdentifier") == channels[1].Str("key"), "only that channel's")
	}
	for _, p := range span(now, now+6*3600, "type", "1") {
		t.Check("GDE-type", p.Str("type") == "movie", "type=1 lists films only")
	}
	day := grid(t, epg, query("channelGridKey", channels[0].Str("gridKey"), "date", time.Now().Format("2006-01-02")))
	t.Check("GDE-day", len(day) > 0, "a channel's day is listed (got %d)", len(day))

	if len(later) > 0 {
		p := later[0]
		again := t.Tree("GDE-details", p.Str("key")).Items()
		t.Check("GDE-details", len(again) == 1 && again[0].Str("title") == p.Str("title"), "a programme can be opened")
	}
	hubs := t.Tree("GDE-hubs", epg+"/hubs/discover?count=5&includeMeta=1").Children["Hub"]
	t.Need("GDE-hubs", len(hubs) > 0, "the start page has rows")
	t.Check("GDE-hubs", len(hubs[0].Items()) == len(channels), "the first row shows what is on (%d)", len(hubs[0].Items()))
}

func grid(t *T, epg string, q url.Values) []*tree.Node {
	out := t.Tree("GDE-grid", epg+"/grid?"+q.Encode()).Items()
	for _, p := range out {
		m := p.First("Media")
		t.Need("GDE-grid", m != nil && m.Has("beginsAt") && m.Has("endsAt") && m.Has("channelIdentifier"), "a programme says when and where it is on")
	}
	return out
}
