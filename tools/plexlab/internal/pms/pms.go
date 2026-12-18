// Package pms prepares the reference Plex Media Server: libraries, scan and
// waiting until the metadata is complete.
package pms

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"plexlab/internal/plex"
	"plexlab/internal/tree"
)

type library struct{ name, kind, agent, scanner, dir string }

var libraries = []library{
	{"Filme", "movie", "tv.plex.agents.movie", "Plex Movie", "/data/movies"},
	{"Serien", "show", "tv.plex.agents.series", "Plex TV Series", "/data/shows"},
}

// Want is what a complete scan finds: top-level items per library.
var Want = map[string]int{"Filme": 5, "Serien": 1}

// Setup creates the libraries if needed and waits for the scan.
func Setup(ctx context.Context, c *plex.Client, logf func(string, ...any)) error {
	have, err := sections(ctx, c)
	if err != nil {
		return err
	}
	for _, l := range libraries {
		if have[l.name] != "" {
			continue
		}
		q := url.Values{"name": {l.name}, "type": {l.kind}, "agent": {l.agent}, "scanner": {l.scanner}, "language": {"de-DE"}, "location": {l.dir}}
		r, err := c.Do(ctx, http.MethodPost, "/library/sections", q, nil)
		if err != nil {
			return err
		}
		if r.Status/100 != 2 {
			return fmt.Errorf("create library %s: status %d: %.300s", l.name, r.Status, r.Body)
		}
		logf("created library %s", l.name)
	}
	// Offer the preferences a home server usually has.
	prefs := url.Values{"AcceptedEULA": {"1"}, "FriendlyName": {"plexlab"}, "sendCrashReports": {"0"}, "PublishServerOnPlexOnlineKey": {"0"}, "FSEventLibraryUpdatesEnabled": {"0"}}
	if r, err := c.Do(ctx, http.MethodPut, "/:/prefs", prefs, nil); err != nil {
		return err
	} else if r.Status/100 != 2 {
		return fmt.Errorf("set preferences: status %d", r.Status)
	}
	deadline := time.Now().Add(5 * time.Minute)
	for {
		missing, err := incomplete(ctx, c)
		if err != nil {
			return err
		}
		if missing == "" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("scan did not finish: %s", missing)
		}
		logf("waiting: %s", missing)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

func sections(ctx context.Context, c *plex.Client) (map[string]string, error) {
	r, err := c.Get(ctx, "/library/sections", nil)
	if err != nil {
		return nil, err
	}
	if r.Status != http.StatusOK {
		return nil, fmt.Errorf("list libraries: status %d", r.Status)
	}
	n, err := tree.Parse(r.Body)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, d := range n.Children["Directory"] {
		out[d.Str("title")] = d.Str("key")
	}
	return out, nil
}

func incomplete(ctx context.Context, c *plex.Client) (string, error) {
	ids, err := sections(ctx, c)
	if err != nil {
		return "", err
	}
	for name, want := range Want {
		r, err := c.Get(ctx, "/library/sections/"+ids[name]+"/all", nil)
		if err != nil {
			return "", err
		}
		n, err := tree.Parse(r.Body)
		if err != nil {
			return "", err
		}
		items := n.Items()
		if len(items) != want {
			return fmt.Sprintf("%s has %d of %d items", name, len(items), want), nil
		}
		for _, it := range items {
			if it.Str("thumb") == "" {
				return fmt.Sprintf("%s: %s has no poster yet", name, it.Str("title")), nil
			}
		}
	}
	return "", nil
}
