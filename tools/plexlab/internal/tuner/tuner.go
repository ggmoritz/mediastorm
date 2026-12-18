// Package tuner is a network tuner of the HDHomeRun kind with a programme
// guide, for testing live TV: four channels that show the lab's test picture
// with the time of day in the second bar.
package tuner

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"log"
	"net/http"
	"os/exec"
	"sync/atomic"
	"time"

	"plexlab/internal/media"
)

// Channel is one entry of the line-up.
type Channel struct{ Number, Name, Codec string }

// Channels covers what German broadcasters send.
var Channels = []Channel{
	{"1", "Lab Eins HD", "h264"},
	{"2", "Lab Zwei SD", "mpeg2video"},
	{"3", "Lab Drei HD", "h264"},
	{"4", "Lab Vier UHD", "hevc"},
}

const tuners = 2

// Server is the device. Base is its own address as others reach it.
type Server struct {
	Base string
	busy atomic.Int32
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// Handler serves discovery, line-up, guide and streams.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /discover.json", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]any{"FriendlyName": "plexlab tuner", "Manufacturer": "Silicondust", "ModelNumber": "HDHR5-4DC", "FirmwareName": "hdhomerun5_dvbc", "FirmwareVersion": "20250101", "DeviceID": "10AB1234", "DeviceAuth": "lab", "TunerCount": tuners, "BaseURL": s.Base, "LineupURL": s.Base + "/lineup.json"})
	})
	m.HandleFunc("GET /lineup_status.json", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]any{"ScanInProgress": 0, "ScanPossible": 1, "Source": "Cable", "SourceList": []string{"Cable"}})
	})
	m.HandleFunc("POST /lineup.post", func(http.ResponseWriter, *http.Request) {})
	m.HandleFunc("GET /lineup.json", func(w http.ResponseWriter, _ *http.Request) {
		var l []any
		for _, c := range Channels {
			hd := 1
			if c.Codec == "mpeg2video" {
				hd = 0
			}
			l = append(l, map[string]any{"GuideNumber": c.Number, "GuideName": c.Name, "HD": hd, "URL": s.Base + "/auto/v" + c.Number})
		}
		reply(w, l)
	})
	// For servers that take an IPTV playlist instead.
	m.HandleFunc("GET /playlist.m3u", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "audio/x-mpegurl")
		fmt.Fprintln(w, "#EXTM3U")
		for _, c := range Channels {
			fmt.Fprintf(w, "#EXTINF:-1 tvg-id=\"lab%s\" tvg-chno=\"%s\" tvg-logo=\"%s\" group-title=\"Lab\",%s\n%s/auto/v%s\n", c.Number, c.Number, Logos[c.Number], c.Name, s.Base, c.Number)
		}
	})
	m.HandleFunc("GET /epg.xml", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.Write(Guide(time.Now()))
	})
	m.HandleFunc("GET /auto/{channel}", s.stream)
	return m
}

func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	var ch *Channel
	for i := range Channels {
		if "v"+Channels[i].Number == r.PathValue("channel") {
			ch = &Channels[i]
		}
	}
	if ch == nil {
		http.NotFound(w, r)
		return
	}
	if s.busy.Add(1) > tuners {
		s.busy.Add(-1)
		w.Header().Set("X-HDHomeRun-Error", "805 All Tuners In Use")
		http.Error(w, "all tuners in use", http.StatusServiceUnavailable)
		return
	}
	defer s.busy.Add(-1)
	enc := map[string][]string{
		"h264":       {"-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-g", "50"},
		"mpeg2video": {"-c:v", "mpeg2video", "-b:v", "4M", "-g", "12"},
		"hevc":       {"-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "log-level=error:keyint=50"},
	}[ch.Codec]
	args := append([]string{"-v", "error", "-re"}, media.LiveInput(SecondOfHour(time.Now()))...)
	args = append(args, enc...)
	args = append(args, "-pix_fmt", "yuv420p", "-c:a", "mp2", "-b:a", "192k", "-metadata", "service_name="+ch.Name, "-f", "mpegts", "pipe:1")
	c := exec.CommandContext(r.Context(), "ffmpeg", args...)
	w.Header().Set("Content-Type", "video/mpeg")
	c.Stdout = w
	if err := c.Run(); err != nil && r.Context().Err() == nil {
		log.Printf("tuner: channel %s: %v", ch.Number, err)
	}
}

// SecondOfHour is what the second bar of a live picture starts with.
func SecondOfHour(t time.Time) int { return t.Minute()*60 + t.Second() }

// Guide is three days of half-hour programmes in XMLTV form, beginning two
// hours ago. Every channel has a film, a series and a programme without
// episode data.
func Guide(now time.Time) []byte {
	type text struct {
		Lang string `xml:"lang,attr,omitempty"`
		Text string `xml:",chardata"`
	}
	type episode struct {
		System string `xml:"system,attr"`
		Text   string `xml:",chardata"`
	}
	type programme struct {
		Start   string   `xml:"start,attr"`
		Stop    string   `xml:"stop,attr"`
		Channel string   `xml:"channel,attr"`
		Title   text     `xml:"title"`
		Sub     *text    `xml:"sub-title,omitempty"`
		Desc    text     `xml:"desc"`
		Date    string   `xml:"date,omitempty"`
		Cat     []text   `xml:"category"`
		Episode *episode `xml:"episode-num,omitempty"`
	}
	type channel struct {
		ID   string   `xml:"id,attr"`
		Name []string `xml:"display-name"`
	}
	doc := struct {
		XMLName xml.Name    `xml:"tv"`
		Gen     string      `xml:"generator-info-name,attr"`
		C       []channel   `xml:"channel"`
		P       []programme `xml:"programme"`
	}{Gen: "plexlab"}
	const stamp = "20060102150405 -0700"
	start := now.Truncate(30 * time.Minute).Add(-2 * time.Hour)
	for ci, c := range Channels {
		id := "lab" + c.Number
		doc.C = append(doc.C, channel{ID: id, Name: []string{c.Name, c.Number}})
		for i := 0; i < 3*48; i++ {
			from := start.Add(time.Duration(i) * 30 * time.Minute)
			p := programme{Start: from.Format(stamp), Stop: from.Add(30 * time.Minute).Format(stamp), Channel: id, Desc: text{"de", "Testsendung des Labors."}}
			switch n := (i + ci) % 3; n {
			case 0:
				p.Title, p.Date, p.Cat = text{"de", "Sintel"}, "2010", []text{{"en", "movie"}}
			case 1:
				slot := int(from.Unix()/1800)/3%20 + 1
				p.Title, p.Sub, p.Cat = text{"de", "Laborserie"}, &text{"de", fmt.Sprintf("Folge %d", slot)}, []text{{"en", "series"}}
				p.Episode = &episode{"xmltv_ns", fmt.Sprintf("0.%d.", slot-1)}
			default:
				p.Title, p.Cat = text{"de", "Labornachrichten"}, []text{{"en", "news"}}
			}
			doc.P = append(doc.P, p)
		}
	}
	b, err := xml.MarshalIndent(doc, "", " ")
	if err != nil {
		panic(err) // the types above always encode
	}
	return append([]byte(xml.Header), b...)
}
