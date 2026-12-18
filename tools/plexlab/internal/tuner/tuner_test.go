package tuner

import (
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"testing"
	"time"

	"plexlab/internal/frame"
)

func TestGuide(t *testing.T) {
	var doc struct {
		C []struct {
			ID string `xml:"id,attr"`
		} `xml:"channel"`
		P []struct {
			Start string `xml:"start,attr"`
			Stop  string `xml:"stop,attr"`
		} `xml:"programme"`
	}
	if err := xml.Unmarshal(Guide(time.Now()), &doc); err != nil || len(doc.C) != len(Channels) || len(doc.P) != len(Channels)*144 {
		t.Fatalf("%v, %d channels, %d programmes", err, len(doc.C), len(doc.P))
	}
	for i := 1; i < 144; i++ {
		if doc.P[i].Start != doc.P[i-1].Stop {
			t.Fatalf("gap before programme %d", i)
		}
	}
}

// Every channel delivers pictures with the current time, and the device has
// only two tuners.
func TestChannels(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	srv := httptest.NewServer((&Server{}).Handler())
	defer srv.Close()
	get := func(ch string) (*http.Response, context.CancelFunc) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		r, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/auto/v"+ch, nil)
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		return res, cancel
	}
	for _, c := range Channels {
		want := SecondOfHour(time.Now())
		res, cancel := get(c.Number)
		data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		img, err := frame.Decode(context.Background(), data, 0)
		if err != nil {
			t.Fatalf("channel %s: %v", c.Number, err)
		}
		if got, err := frame.Second(img); err != nil || got < want || got > want+5 {
			t.Errorf("channel %s shows second %d (%v), want %d", c.Number, got, err, want)
		}
		time.Sleep(200 * time.Millisecond)
	}
	a, stopA := get("1")
	b, stopB := get("1")
	c, stopC := get("2")
	if a.StatusCode != 200 || b.StatusCode != 200 || c.StatusCode != 503 {
		t.Errorf("status %d, %d, %d for three viewers", a.StatusCode, b.StatusCode, c.StatusCode)
	}
	stopA()
	stopB()
	stopC()
}
