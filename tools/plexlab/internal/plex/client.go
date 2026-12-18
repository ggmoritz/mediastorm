// Package plex is a small HTTP client that talks to a Plex Media Server the
// way a named official app does.
package plex

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// App is the identity an app sends with every request. Values marked
// "recorded" come from a recording of the real app; the others are assembled
// from documentation and must be replaced once the app was recorded.
type App struct {
	Name     string
	JSON     bool // asks for JSON; otherwise XML
	Recorded bool
	Headers  map[string]string
}

// Apps are the identities the flows run with.
var Apps = []App{
	{Name: "web", JSON: true, Headers: map[string]string{
		"X-Plex-Product": "Plex Web", "X-Plex-Version": "4.160.0", "X-Plex-Platform": "Chrome", "X-Plex-Platform-Version": "143.0",
		"X-Plex-Device": "Windows", "X-Plex-Device-Name": "Chrome", "X-Plex-Features": "external-media,indirect-media,hub-style-list",
		"X-Plex-Model": "bundled", "X-Plex-Language": "de", "X-Plex-Client-Identifier": "plexlab-web"}},
	{Name: "android", JSON: true, Headers: map[string]string{
		"X-Plex-Product": "Plex for Android (Mobile)", "X-Plex-Version": "2026.10.0", "X-Plex-Platform": "Android", "X-Plex-Platform-Version": "16",
		"X-Plex-Device": "Pixel 8", "X-Plex-Device-Name": "Pixel 8", "X-Plex-Language": "de", "X-Plex-Client-Identifier": "plexlab-android",
		"X-Plex-Provides": "player,controller"}},
	{Name: "androidtv", JSON: false, Headers: map[string]string{
		"X-Plex-Product": "Plex for Android (TV)", "X-Plex-Version": "10.20.0", "X-Plex-Platform": "Android", "X-Plex-Platform-Version": "14",
		"X-Plex-Device": "Google TV", "X-Plex-Device-Name": "Google TV", "X-Plex-Language": "de", "X-Plex-Client-Identifier": "plexlab-androidtv"}},
	{Name: "ios", JSON: false, Headers: map[string]string{
		"X-Plex-Product": "Plex for iOS", "X-Plex-Version": "8.40", "X-Plex-Platform": "iOS", "X-Plex-Platform-Version": "19.1",
		"X-Plex-Device": "iPhone", "X-Plex-Device-Name": "iPhone", "X-Plex-Language": "de", "X-Plex-Client-Identifier": "plexlab-ios"}},
}

// AppByName returns the identity with that name.
func AppByName(name string) (App, error) {
	for _, a := range Apps {
		if a.Name == name {
			return a, nil
		}
	}
	return App{}, fmt.Errorf("unknown app %q", name)
}

// Client sends requests to one server as one app.
type Client struct {
	Base  string
	Token string
	App   App
	HTTP  *http.Client
}

// New returns a client for the server at base.
func New(base, token string, app App) *Client {
	return &Client{Base: strings.TrimRight(base, "/"), Token: token, App: app, HTTP: &http.Client{Timeout: 60 * time.Second}}
}

// Response is an answer with its whole body.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
	URL    string
}

// URL returns the absolute URL of a path on the server.
func (c *Client) URL(path string, q url.Values) string {
	u := path
	if !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "https://") {
		u = c.Base + path
	}
	if len(q) > 0 {
		sep := "?"
		if strings.Contains(u, "?") {
			sep = "&"
		}
		u += sep + q.Encode()
	}
	return u
}

// Do sends a request with the app's headers plus extra ones ("" removes one).
func (c *Client) Do(ctx context.Context, method, path string, q url.Values, extra map[string]string) (*Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.URL(path, q), nil)
	if err != nil {
		return nil, err
	}
	for k, v := range c.App.Headers {
		req.Header.Set(k, v)
	}
	if c.Token != "" {
		req.Header.Set("X-Plex-Token", c.Token)
	}
	if c.App.JSON {
		req.Header.Set("Accept", "application/json")
	} else {
		req.Header.Set("Accept", "application/xml")
	}
	for k, v := range extra {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 256<<20))
	if err != nil {
		return nil, err
	}
	return &Response{Status: res.StatusCode, Header: res.Header, Body: body, URL: req.URL.String()}, nil
}

// Get is Do with GET and no extra headers.
func (c *Client) Get(ctx context.Context, path string, q url.Values) (*Response, error) {
	return c.Do(ctx, http.MethodGet, path, q, nil)
}

// JSON decodes the body as a generic JSON object.
func (r *Response) JSON() (map[string]any, error) {
	var v map[string]any
	dec := json.NewDecoder(bytes.NewReader(r.Body))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("%s: not JSON: %w", r.URL, err)
	}
	return v, nil
}
