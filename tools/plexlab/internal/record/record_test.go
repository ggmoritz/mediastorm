package record

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const secret = "sEcReTtOkEn1234567890"

// Nothing secret may reach the file, wherever it appears in an exchange.
func TestRecordingHasNoSecrets(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Plex-Token") != secret {
			t.Errorf("upstream did not get the token")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"MediaContainer":{"myPlexUsername":"someone@mail.example","authToken": "%s","publicAddress":"93.184.216.34","url":"https://93-184-216-34.0123456789abcdef0123456789abcdef.plex.direct:32400/x?X-Plex-Token=%s","lan":"192.168.1.5","version":"1.43.6.11212","title":"Sintel"}}`, secret, secret)
	}))
	defer up.Close()
	dir := t.TempDir()
	p, err := New(up.URL, dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(p)
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/library?X-Plex-Token="+secret+"&uri=x%3FX-Plex-Token%3D"+secret+"&a=1", nil)
	req.Header.Set("X-Plex-Token", secret)
	req.Header.Set("X-Plex-Product", "Plex Web")
	// The Android app sends its push address and advertising id.
	req.Header.Set("X-Plex-Device-Notification-Token", "pushaddr:APA91bSECRET")
	req.Header.Set("X-Plex-Advertising-Identifier", "2d1a8fa2-0000-4f00-8000-advertising")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(body), secret) {
		t.Fatal("the app must get the unchanged answer")
	}
	p.Close()
	raw, err := os.ReadFile(filepath.Join(dir, "exchanges.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{secret, "someone@", "93.184", "93-184", "0123456789abcdef0123456789abcdef", "APA91bSECRET", "advertising"} {
		if strings.Contains(string(raw), bad) {
			t.Errorf("recording contains %q:\n%s", bad, raw)
		}
	}
	for _, want := range []string{"192.168.1.5", "1.43.6.11212", "Sintel", "TOKEN-1"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("recording lost %q", want)
		}
	}
	ex, err := Read(dir)
	if err != nil || len(ex) != 1 || ex[0].App != "Plex Web" || ex[0].Status != 200 {
		t.Fatalf("read back: %v %+v", err, ex)
	}
}
