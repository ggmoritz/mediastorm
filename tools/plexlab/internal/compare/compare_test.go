package compare

import (
	"context"
	"net/http/httptest"
	"testing"

	"plexlab/internal/faults"
	"plexlab/internal/plex"
	"plexlab/internal/schema"
)

const reference = "http://127.0.0.1:32500"

// The comparison must be silent for the real server against itself and speak
// up for the faults that change the form of an answer.
func TestCompareAgainstReference(t *testing.T) {
	app := plex.Apps[0]
	c := plex.New(reference, "", app)
	if _, err := c.Get(context.Background(), "/identity", nil); err != nil {
		t.Skip("the reference server is not running")
	}
	spec, err := schema.Load("../../spec/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	client := func(base string) func(string) *plex.Client {
		return func(name string) *plex.Client {
			a, _ := plex.AppByName(name)
			return plex.New(base, "", a)
		}
	}
	run := func(base string) int {
		ref, got := client(reference), client(base)
		m, err := NewMap(context.Background(), ref("web"), got("web"))
		if err != nil {
			t.Fatal(err)
		}
		issues, n, err := Run(context.Background(), ref, got, m, Builtin(m), spec)
		if err != nil || n < 50 {
			t.Fatalf("%d compared: %v", n, err)
		}
		return len(issues)
	}
	if n := run(reference); n != 0 {
		t.Errorf("the real server differs from itself in %d places", n)
	}
	for _, f := range faults.All {
		switch f.Name {
		case "no-transcoder-flags", "no-total-size", "no-resolution", "no-check-files":
			h, err := faults.Proxy(reference, f)
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(h)
			if n := run(srv.URL); n == 0 {
				t.Errorf("fault %s went unnoticed", f.Name)
			}
			srv.Close()
		}
	}
}
