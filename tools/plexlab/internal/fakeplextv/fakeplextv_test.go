package fakeplextv

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

type caller struct {
	t    *testing.T
	base string
	head map[string]string
}

func (c caller) do(method, path, token string, body io.Reader, extra ...string) (int, string) {
	c.t.Helper()
	r, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		c.t.Fatal(err)
	}
	r.Header.Set("Accept", "application/json")
	for k, v := range c.head {
		r.Header.Set(k, v)
	}
	if token != "" {
		r.Header.Set("X-Plex-Token", token)
	}
	for i := 0; i+1 < len(extra); i += 2 {
		r.Header.Set(extra[i], extra[i+1])
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// The whole life of a server: PIN, claim, publish, presence, certificate,
// users, removal, and the refusals on the way.
func TestServerLifecycle(t *testing.T) {
	s, err := New()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	defer srv.Close()
	want := func(what string, got, status int) {
		t.Helper()
		if got != status {
			t.Fatalf("%s: status %d, want %d", what, got, status)
		}
	}
	setup := caller{t, srv.URL, map[string]string{"X-Plex-Client-Identifier": "setup", "X-Plex-Product": "Bridge"}}
	server := caller{t, srv.URL, map[string]string{"X-Plex-Client-Identifier": "machine1", "X-Plex-Product": "Plex Media Server", "X-Plex-Provides": "server", "X-Plex-Device-Name": "Lab"}}

	code, b := setup.do("POST", "/api/v2/pins?strong=true", "", nil)
	want("pin", code, 201)
	var p struct {
		ID        int64   `json:"id"`
		Code      string  `json:"code"`
		AuthToken *string `json:"authToken"`
	}
	json.Unmarshal([]byte(b), &p)
	pinPath := strconv.FormatInt(p.ID, 10)
	code, _ = server.do("GET", "/api/v2/pins/"+pinPath, "", nil)
	want("pin seen by another client", code, 404)
	code, _ = setup.do("POST", "/_lab/approve", "", strings.NewReader(`{"Code":"`+p.Code+`"}`))
	want("approve", code, 200)
	_, b = setup.do("GET", "/api/v2/pins/"+pinPath, "", nil)
	json.Unmarshal([]byte(b), &p)
	if p.AuthToken == nil {
		t.Fatalf("no token after approval: %s", b)
	}
	account := *p.AuthToken

	_, b = setup.do("GET", "/api/claim/token.json", account, nil)
	var c struct {
		Token string `json:"token"`
	}
	json.Unmarshal([]byte(b), &c)
	code, _ = setup.do("POST", "/api/claim/exchange?token="+c.Token, "", nil)
	want("claim without server identity", code, 401)
	code, b = server.do("POST", "/api/claim/exchange?token="+c.Token, "", nil)
	want("claim", code, 200)
	tok := regexp.MustCompile(`<authentication-token>([^<]+)`).FindStringSubmatch(b)[1]
	code, _ = server.do("POST", "/api/claim/exchange?token="+c.Token, "", nil)
	want("claim code used twice", code, 401)

	publish := func(uris ...string) int {
		q := url.Values{"httpsEnabled": {"1"}, "Connection[][uri]": uris}
		code, _ := server.do("PUT", "/devices/machine1?"+q.Encode(), tok, nil)
		return code
	}
	want("publish CGNAT", publish("http://192.168.1.5:32400", "http://100.100.1.1:32400"), 422)
	want("publish", publish("http://192.168.1.5:32400"), 200)
	_, b = setup.do("GET", "/api/v2/resources?includeHttps=1", account, nil)
	if !strings.Contains(b, "https://192-168-1-5.") || !strings.Contains(b, `"uri":"http://192.168.1.5:32400"`) || !strings.Contains(b, `"presence":false`) {
		t.Fatalf("resources: %s", b)
	}

	res, err := http.Get(srv.URL + "/sub/eventsource/1001/machine1?X-Plex-Token=" + tok)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	lines := make(chan string, 8)
	go func() {
		for sc := bufio.NewScanner(res.Body); sc.Scan(); {
			lines <- sc.Text()
		}
	}()
	code, _ = server.do("PUT", "/api/servers/machine1/connectivity?asyncIdentifier=x1", tok, nil)
	want("connectivity", code, 200)
	select {
	case l := <-lines:
		if !strings.Contains(l, `asyncIdentifier="x1"`) {
			t.Fatalf("event %q", l)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}

	code, _ = server.do("GET", "/api/v2/server/access_tokens", account, nil)
	want("access tokens with the account token", code, 403)
	code, _ = server.do("GET", "/api/v2/server/access_tokens", tok, nil)
	want("access tokens before servers.xml", code, 403)
	code, _ = server.do("POST", "/servers.xml", tok, strings.NewReader(`<MediaContainer><Server name="lab" port="32400" machineIdentifier="machine1"/></MediaContainer>`))
	want("servers.xml", code, 200)
	code, b = server.do("GET", "/api/v2/server/access_tokens", tok, nil)
	want("access tokens", code, 200)
	if strings.Count(b, "<access_token ") != 3 {
		t.Fatalf("access tokens: %s", b)
	}

	// Certificate.
	s.CSRLimit = 0
	cert := "/api/v2/devices/machine1/certificate"
	code, _ = server.do("GET", cert+"/subject", tok, nil)
	want("subject as JSON", code, 406)
	_, b = server.do("GET", cert+"/subject", tok, nil, "Accept", "application/xml")
	sub, err := base64.StdEncoding.DecodeString(regexp.MustCompile(` subject="([^"]+)"`).FindStringSubmatch(b)[1])
	if err != nil {
		t.Fatal(err)
	}
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	send := func(raw []byte, fileName string) int {
		der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{RawSubject: raw}, key)
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		m := multipart.NewWriter(&buf)
		w, _ := m.CreatePart(textproto.MIMEHeader{"Content-Disposition": {`form-data; name="file"` + fileName}, "Content-Type": {"application/x-pem-file"}})
		pem.Encode(w, &pem.Block{Type: "NEW CERTIFICATE REQUEST", Bytes: der})
		m.Close()
		code, _ := server.do("PUT", cert+"/csr?reason=missing", tok, &buf, "Content-Type", m.FormDataContentType())
		return code
	}
	want("CSR with a file name", send(sub, `; filename="x.pem"`), 422)
	want("CSR", send(sub, ""), 200)
	code, _ = server.do("GET", cert+"/download", tok, nil)
	want("download too early", code, 202)
	time.Sleep(400 * time.Millisecond)
	code, b = server.do("GET", cert+"/download", tok, nil)
	want("download", code, 200)
	block, _ := pem.Decode([]byte(b))
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(s.CA())
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: strings.Replace(leaf.DNSNames[0], "*", "192-168-1-5", 1)}); err != nil {
		t.Fatal(err)
	}
	s.CSRLimit = time.Hour
	want("second CSR", send(sub, ""), 429)

	// Failures on demand, then removal.
	setup.do("POST", "/_lab/fail", "", strings.NewReader(`{"path":"/api/v2/user","status":503,"count":1}`))
	code, _ = setup.do("GET", "/api/v2/user", account, nil)
	want("injected failure", code, 503)
	code, _ = setup.do("GET", "/api/v2/user", account, nil)
	want("after the failure", code, 200)
	_, b = setup.do("GET", "/devices.xml", account, nil)
	id := regexp.MustCompile(` id="(\d+)"`).FindStringSubmatch(b)[1]
	code, _ = setup.do("DELETE", "/devices/"+id+".xml", account, nil)
	want("delete", code, 200)
	code, _ = server.do("GET", "/api/v2/server/access_tokens", tok, nil)
	want("token of a removed server", code, 401)
}
