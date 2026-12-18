package flows

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"plexlab/internal/tree"
)

func init() {
	register("events", "the server reports changes over the websocket", events)
	register("subtitles", "external subtitles load without headers", subtitles)
}

// event is one NotificationContainer.
type event struct {
	Type          string
	TimelineEntry []struct {
		Identifier, SectionID, ItemID string
		State                         *int
	}
	PlaySessionStateNotification []struct {
		SessionKey, RatingKey, Key, State string
		ViewOffset                        int
	}
}

// listen opens the notification websocket like an app: the token in the URL
// and no Plex headers, because browsers cannot send any. The little client
// here reads text frames, which is all the server sends.
func listen(t *T) (<-chan event, func(), error) {
	u, err := url.Parse(t.C.URL("/:/websockets/notifications", query("X-Plex-Token", t.C.Token)))
	if err != nil {
		return nil, nil, err
	}
	if u.Scheme != "http" {
		return nil, nil, fmt.Errorf("the lab speaks websocket only over http")
	}
	c, err := net.DialTimeout("tcp", u.Host, 10*time.Second)
	if err != nil {
		return nil, nil, err
	}
	fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\nOrigin: http://%s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: %s\r\n\r\n",
		u.RequestURI(), u.Host, u.Host, base64.StdEncoding.EncodeToString([]byte("plexlab-websocke")))
	in := bufio.NewReader(c)
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	res, err := http.ReadResponse(in, nil)
	if err != nil || res.StatusCode != http.StatusSwitchingProtocols {
		c.Close()
		if err == nil {
			err = fmt.Errorf("status %d", res.StatusCode)
		}
		return nil, nil, err
	}
	c.SetReadDeadline(time.Now().Add(2 * time.Minute))
	out := make(chan event, 1000)
	go func() {
		defer close(out)
		var msg []byte
		for {
			var h [2]byte
			if _, err := io.ReadFull(in, h[:]); err != nil {
				return
			}
			n := uint64(h[1] & 0x7f)
			switch n {
			case 126:
				var b [2]byte
				if _, err := io.ReadFull(in, b[:]); err != nil {
					return
				}
				n = uint64(binary.BigEndian.Uint16(b[:]))
			case 127:
				var b [8]byte
				if _, err := io.ReadFull(in, b[:]); err != nil {
					return
				}
				n = binary.BigEndian.Uint64(b[:])
			}
			if n > 16<<20 {
				return
			}
			b := make([]byte, n)
			if _, err := io.ReadFull(in, b); err != nil {
				return
			}
			if h[0]&0x0f > 2 { // ping, pong, close
				continue
			}
			msg = append(msg, b...)
			if h[0]&0x80 == 0 {
				continue
			}
			var v struct{ NotificationContainer event }
			if json.Unmarshal(msg, &v) == nil {
				select {
				case out <- v.NotificationContainer:
				default:
				}
			}
			msg = nil
		}
	}()
	return out, func() { c.Close() }, nil
}

func events(t *T) {
	l := library(t)
	path := l.key(t, bunny)
	key := path[strings.LastIndex(path, "/")+1:]
	in, stop, err := listen(t)
	t.Need("NOT-01", err == nil, "the websocket opens with the token in the URL alone (%v)", err)
	defer stop()
	wait := func(ok func(event) bool) bool {
		end := time.After(20 * time.Second)
		for {
			select {
			case e, open := <-in:
				if !open {
					return false
				}
				if ok(e) {
					return true
				}
			case <-end:
				return false
			}
		}
	}
	t.do("NOT-02", http.MethodPut, path+"/refresh", 200)
	t.Check("NOT-02", wait(func(e event) bool {
		for _, x := range e.TimelineEntry {
			if e.Type == "timeline" && x.ItemID == key && x.Identifier == "com.plexapp.plugins.library" && x.SectionID == l.movies && x.State != nil && *x.State == 5 {
				return true
			}
		}
		return false
	}), "refreshing a title ends with a timeline event of state 5 that names title and library")
	defer t.do("SES-scrobble", http.MethodGet, "/:/unscrobble", 200, "identifier", "com.plexapp.plugins.library", "key", key)
	t.play(path, "600000", "5000")
	for _, want := range []string{"playing", "stopped"} {
		t.Check("NOT-03", wait(func(e event) bool {
			for _, x := range e.PlaySessionStateNotification {
				if e.Type == "playing" && x.RatingKey == key && x.Key == path && x.SessionKey != "" && x.State == want && x.ViewOffset == 5000 {
					return true
				}
			}
			return false
		}), "a playback is announced as %s with its position", want)
	}
}

func subtitles(t *T) {
	l := library(t)
	_, _, subs := version(t, l.key(t, steel), "", "3")
	external := 0
	for _, s := range subs {
		if s.Str("key") == "" {
			continue
		}
		external++
		for _, u := range []string{s.Str("key"), s.Str("key") + ".srt"} {
			q := query("X-Plex-Token", t.C.Token)
			if strings.HasSuffix(u, ".srt") {
				q.Set("encoding", "utf-8")
			}
			r, err := bare(t, t.C.URL(u, q))
			if t.Check("PLY-extsub", err == nil && r.Status == 200, "the external subtitle loads without headers (%v)", statusOf(r, err)) {
				t.Check("PLY-extsub", utf8.Valid(r.Body) && strings.Contains(string(r.Body), "-->"), "the external subtitle is SRT in UTF-8")
			}
		}
	}
	t.Check("PLY-extsub", external == 1, "Tears of Steel has one external subtitle with a key (got %d)", external)

	// Next to a copied picture a text subtitle comes as ASS, whatever it was.
	// The real server may draw it instead, above all if it has to encode.
	path := l.key(t, sintel)
	v, part, texts := version(t, path, "1080", "3")
	t.Need("PLY-sub", len(texts) == 4, "the 1080p version has four subtitles (got %d)", len(texts))
	for _, n := range []int{1, 3} {
		choose(t, part, "subtitle", texts[n].Str("id"))
		c := convert(t, path, "hls", map[string]string{"mediaIndex": strconv.Itoa(v), "subtitles": "auto", "maxVideoBitrate": "", "videoResolution": ""})
		var chosen *tree.Node
		for _, s := range c.decision.Items()[0].First("Media").First("Part").Children["Stream"] {
			if s.Str("streamType") == "3" {
				chosen = s
			}
		}
		t.Need("PLY-sub", chosen != nil, "the decision names the subtitle")
		if chosen.Str("decision") == "burn" && (n == 3 || t.C.App.Name != "web") {
			continue // drawn into the picture instead
		}
		t.Check("PLY-sub", chosen.Str("codec") == "ass" && chosen.Str("format") == "ass" && chosen.Str("location") == "segments-subs" && chosen.Str("decision") == "transcode",
			"the subtitle is sent as ASS (%s, %s, %s, %s)", chosen.Str("codec"), chosen.Str("format"), chosen.Str("location"), chosen.Str("decision"))
		c.open()
		r, err := partly(t, strings.Replace(c.start, "/start.m3u8", "/subtitles", 1), 5*time.Second)
		body := string(r)
		t.Check("PLY-sub", err == nil && strings.HasPrefix(body, "[Script Info]") && strings.Contains(body, "[Events]") && strings.Contains(body, "Dialogue: ") && strings.Contains(body, "SUB "),
			"the subtitle is a complete ASS script (%v, %.80q)", err, body)
		c.stop()
	}
	choose(t, part, "subtitle", "0")
}

// partly reads what arrives in a while: the real server sends subtitles as
// fast as it converts the video.
func partly(t *T, u string, wait time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(t, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", res.StatusCode)
	}
	body, _ := io.ReadAll(res.Body)
	return body, nil
}
