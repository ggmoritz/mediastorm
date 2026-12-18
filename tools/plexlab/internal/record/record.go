// Package record is a proxy between an app and a server that writes down every
// exchange, including websocket messages. Recordings of real apps on the real
// server are the ground truth: they show what an app asks, in which order,
// and what it accepts as an answer.
//
// Tokens, e-mail addresses, user names and public addresses are replaced
// before anything is written (see Scrubber).
package record

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Exchange is one line of a recording.
type Exchange struct {
	N       int               `json:"n"`
	At      float64           `json:"at"` // seconds since the recording began
	App     string            `json:"app,omitempty"`
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Query   string            `json:"query,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	ReqBody string            `json:"reqBody,omitempty"`
	Status  int               `json:"status"`
	Took    float64           `json:"took"`
	Answer  map[string]string `json:"answer,omitempty"` // response headers
	Body    string            `json:"body,omitempty"`   // text bodies
	Size    int64             `json:"size"`
	SHA     string            `json:"sha,omitempty"` // binary bodies
	// Frames are the text messages of a websocket; "<" from the server.
	Frames []string `json:"frames,omitempty"`
}

const maxText = 4 << 20

// Proxy records the traffic to one upstream.
type Proxy struct {
	upstream *url.URL
	scrub    *Scrubber
	start    time.Time
	mu       sync.Mutex
	n        int
	out      *os.File
	rp       *httputil.ReverseProxy
	open     sync.WaitGroup // exchanges still running
}

// New creates a recording in dir.
func New(upstream, dir string) (*Proxy, error) {
	u, err := url.Parse(upstream)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "exchanges.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}
	p := &Proxy{upstream: u, scrub: NewScrubber(), start: time.Now(), out: f}
	p.rp = &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(u)
			r.Out.Host = r.In.Host
			// Add nothing: with X-Forwarded-For the real server asks for a token.
			// Keep answers readable.
			r.Out.Header.Del("Accept-Encoding")
		},
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableCompression: true, MaxIdleConnsPerHost: 64},
		FlushInterval: -1,
	}
	return p, nil
}

// Close waits for running exchanges and ends the recording. Stop the HTTP
// server first.
func (p *Proxy) Close() error {
	p.open.Wait()
	return p.out.Close()
}

func (p *Proxy) write(e *Exchange) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.n++
	e.N = p.n
	b, err := json.Marshal(e)
	if err == nil {
		_, err = p.out.Write(append(b, '\n'))
	}
	if err != nil {
		log.Printf("record: %v", err)
	}
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.open.Add(1)
	defer p.open.Done()
	began := time.Now()
	e := &Exchange{At: began.Sub(p.start).Seconds(), App: appOf(r), Method: r.Method, Path: p.scrub.Text(r.URL.Path), Query: p.scrub.Query(r.URL.RawQuery), Headers: p.scrub.Headers(r.Header)}
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		p.websocket(w, r, e)
		return
	}
	var reqBody bytes.Buffer
	if r.Body != nil {
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.TeeReader(r.Body, &limited{&reqBody, maxText}), r.Body}
	}
	rec := &recorder{ResponseWriter: w, sum: sha256.New()}
	p.rp.ServeHTTP(rec, r)
	e.Status, e.Size, e.Took = rec.status, rec.size, time.Since(began).Seconds()
	e.Answer = p.scrub.Headers(rec.Header())
	e.ReqBody = p.scrub.Text(reqBody.String())
	// The web app's own files are neither needed nor ours to keep.
	if rec.text && !strings.HasPrefix(r.URL.Path, "/web/") {
		e.Body = p.scrub.Text(string(gunzip(rec.buf.Bytes(), rec.Header().Get("Content-Encoding"))))
	} else {
		e.SHA = hex.EncodeToString(rec.sum.Sum(nil))[:16]
	}
	p.write(e)
}

func appOf(r *http.Request) string {
	get := func(k string) string {
		if v := r.Header.Get(k); v != "" {
			return v
		}
		return r.URL.Query().Get(k)
	}
	return strings.TrimSpace(get("X-Plex-Product") + " " + get("X-Plex-Version"))
}

func gunzip(b []byte, enc string) []byte {
	if enc != "gzip" {
		return b
	}
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return b
	}
	out, _ := io.ReadAll(z)
	return out
}

type limited struct {
	b   *bytes.Buffer
	max int
}

func (l *limited) Write(p []byte) (int, error) {
	if l.b.Len() < l.max {
		l.b.Write(p)
	}
	return len(p), nil
}

type recorder struct {
	http.ResponseWriter
	status int
	size   int64
	text   bool
	buf    bytes.Buffer
	sum    interface {
		io.Writer
		Sum([]byte) []byte
	}
}

func (r *recorder) WriteHeader(status int) {
	if r.status == 0 || r.status == 101 {
		r.status = status
		ct := r.Header().Get("Content-Type")
		r.text = strings.HasPrefix(ct, "text/") || strings.Contains(ct, "json") || strings.Contains(ct, "xml") || strings.Contains(ct, "mpegurl") || ct == ""
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.WriteHeader(http.StatusOK)
	}
	r.size += int64(len(b))
	if r.text && r.buf.Len() < maxText {
		r.buf.Write(b)
	}
	r.sum.Write(b)
	return r.ResponseWriter.Write(b)
}

func (r *recorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// websocket joins both connections and notes the text messages.
func (p *Proxy) websocket(w http.ResponseWriter, r *http.Request, e *Exchange) {
	defer func() { p.write(e) }()
	e.Status = http.StatusBadGateway
	host := p.upstream.Host
	if p.upstream.Port() == "" {
		host = net.JoinHostPort(host, map[string]string{"http": "80", "https": "443"}[p.upstream.Scheme])
	}
	var up net.Conn
	var err error
	if p.upstream.Scheme == "https" {
		up, err = tls.Dial("tcp", host, &tls.Config{InsecureSkipVerify: true})
	} else {
		up, err = net.Dial("tcp", host)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer up.Close()
	out := r.Clone(r.Context())
	// Compressed messages could not be read here.
	out.Header.Del("Sec-Websocket-Extensions")
	if err := out.Write(up); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	br := bufio.NewReader(up)
	res, err := http.ReadResponse(br, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	e.Status, e.Answer = res.StatusCode, p.scrub.Headers(res.Header)
	if res.StatusCode != http.StatusSwitchingProtocols {
		for k, v := range res.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(res.StatusCode)
		io.Copy(w, res.Body)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		return
	}
	down, buf, err := hj.Hijack()
	if err != nil {
		return
	}
	defer down.Close()
	if err := res.Write(down); err != nil {
		return
	}
	var mu sync.Mutex
	note := func(dir string) func(string) {
		return func(text string) {
			mu.Lock()
			defer mu.Unlock()
			if len(e.Frames) < 2000 {
				e.Frames = append(e.Frames, fmt.Sprintf("%s%.2f %s", dir, time.Since(p.start).Seconds(), p.scrub.Text(text)))
			}
		}
	}
	done := make(chan struct{}, 2)
	go func() { copyFrames(down, br, note("<")); done <- struct{}{} }()
	go func() { copyFrames(up, buf.Reader, note(">")); done <- struct{}{} }()
	<-done
	mu.Lock() // the other direction may still be noting
	defer mu.Unlock()
}

// copyFrames forwards websocket frames unchanged and reports the text ones.
func copyFrames(dst io.Writer, src *bufio.Reader, text func(string)) {
	for {
		head := make([]byte, 2, 14)
		if _, err := io.ReadFull(src, head); err != nil {
			return
		}
		n := int64(head[1] & 0x7f)
		ext := map[int64]int{126: 2, 127: 8}[n]
		if head[1]&0x80 != 0 {
			ext += 4
		}
		rest := make([]byte, ext)
		if _, err := io.ReadFull(src, rest); err != nil {
			return
		}
		switch n {
		case 126:
			n = int64(rest[0])<<8 | int64(rest[1])
		case 127:
			n = 0
			for _, b := range rest[:8] {
				n = n<<8 | int64(b)
			}
		}
		if n > 64<<20 {
			return
		}
		body := make([]byte, n)
		if _, err := io.ReadFull(src, body); err != nil {
			return
		}
		if _, err := dst.Write(append(append(head, rest...), body...)); err != nil {
			return
		}
		if head[0]&0x0f == 1 {
			if head[1]&0x80 != 0 {
				key := rest[len(rest)-4:]
				for i := range body {
					body[i] ^= key[i%4]
				}
			}
			text(string(body))
		}
	}
}

// Read loads a recording.
func Read(dir string) ([]Exchange, error) {
	f, err := os.Open(filepath.Join(dir, "exchanges.jsonl"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Exchange
	dec := json.NewDecoder(f)
	for {
		var e Exchange
		if err := dec.Decode(&e); err == io.EOF {
			return out, nil
		} else if err != nil {
			return out, err
		}
		out = append(out, e)
	}
}
