// Package flows plays through what an app does with a server, request by
// request, and judges the result like a viewer would: the right picture at
// the right second, the right audio track, the right watched state.
//
// Every check must pass on the real Plex Media Server first; only then does a
// failure on another server mean anything. Check ids refer to
// PLEX_CLIENT_REQUIREMENTS.md where one exists.
package flows

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"plexlab/internal/plex"
	"plexlab/internal/tree"
)

// Result is the outcome of one check.
type Result struct {
	Flow, App, ID, Msg string
	OK, Skipped        bool
}

// T is handed to a flow.
type T struct {
	context.Context
	C       *plex.Client
	flow    string
	results *[]Result
	session int
}

type abort struct{}

// Check records one verdict.
func (t *T) Check(id string, ok bool, format string, a ...any) bool {
	*t.results = append(*t.results, Result{Flow: t.flow, App: t.C.App.Name, ID: id, OK: ok, Msg: fmt.Sprintf(format, a...)})
	return ok
}

// Need is Check, but ends the flow when it fails.
func (t *T) Need(id string, ok bool, format string, a ...any) {
	if !t.Check(id, ok, format, a...) {
		panic(abort{})
	}
}

// Skip ends the flow without a verdict.
func (t *T) Skip(format string, a ...any) {
	*t.results = append(*t.results, Result{Flow: t.flow, App: t.C.App.Name, ID: "skip", OK: true, Skipped: true, Msg: fmt.Sprintf(format, a...)})
	panic(abort{})
}

// Session returns a new playback session id.
func (t *T) Session() string {
	t.session++
	return fmt.Sprintf("plexlab-%s-%s-%d-%d", t.C.App.Name, t.flow, t.session, time.Now().UnixNano()%1e9)
}

// Get fetches a path and requires status 200.
func (t *T) Get(id, path string, kv ...string) *plex.Response {
	r, err := t.C.Get(t, path, query(kv...))
	t.Need(id, err == nil, "GET %s answers (%v)", path, err)
	t.Need(id, r.Status == http.StatusOK, "GET %s is 200 (got %d: %.200s)", path, r.Status, r.Body)
	return r
}

// Tree fetches a path and parses the answer; a failure ends the flow.
func (t *T) Tree(id, path string, kv ...string) *tree.Node {
	n, err := tree.Parse(t.Get(id, path, kv...).Body)
	t.Need(id, err == nil, "%s parses (%v)", path, err)
	return n
}

// Flow is one scenario.
type Flow struct {
	Name, Help string
	Run        func(*T)
}

// All lists the flows in the order they run.
var All []Flow

func register(name, help string, run func(*T)) { All = append(All, Flow{name, help, run}) }

// Options selects what runs; empty lists mean everything.
type Options struct {
	Flows, Apps []string
}

// Run executes the flows against one server.
func Run(ctx context.Context, base, token string, o Options, logf func(string, ...any)) []Result {
	var results []Result
	for _, app := range plex.Apps {
		if len(o.Apps) > 0 && !slices.Contains(o.Apps, app.Name) {
			continue
		}
		for _, f := range All {
			if len(o.Flows) > 0 && !slices.Contains(o.Flows, f.Name) || ctx.Err() != nil {
				continue
			}
			start, before := time.Now(), len(results)
			t := &T{Context: ctx, C: plex.New(base, token, app), flow: f.Name, results: &results}
			runOne(t, f)
			bad := 0
			for _, r := range results[before:] {
				if !r.OK {
					bad++
				}
			}
			state := "ok"
			if bad > 0 {
				state = fmt.Sprintf("%d FAILED", bad)
			}
			logf("%-10s %-10s %4d checks  %-10s %5.1fs", app.Name, f.Name, len(results)-before, state, time.Since(start).Seconds())
		}
	}
	return results
}

// runOne runs a flow; a check that ends it and a crash on an unexpected
// answer both leave the other flows running.
func runOne(t *T, f Flow) {
	defer func() {
		if p := recover(); p != nil {
			if _, ok := p.(abort); !ok {
				t.Check("crash", false, "the answer has an unexpected form: %v", p)
			}
		}
	}()
	f.Run(t)
}

// Report prints the failures, one line per distinct check.
func Report(results []Result, printf func(string, ...any)) (failed int) {
	apps := map[string][]string{}
	var order []string
	ok, skipped := 0, 0
	for _, r := range results {
		switch {
		case r.Skipped:
			skipped++
			printf("SKIP %-10s %s [%s]\n", r.Flow, r.Msg, r.App)
		case r.OK:
			ok++
		default:
			failed++
			k := fmt.Sprintf("%-10s %-12s %s", r.Flow, r.ID, r.Msg)
			if apps[k] == nil {
				order = append(order, k)
			}
			if !slices.Contains(apps[k], r.App) {
				apps[k] = append(apps[k], r.App)
			}
		}
	}
	for _, k := range order {
		printf("FAIL %s [%s]\n", k, strings.Join(apps[k], ","))
	}
	printf("%d passed, %d failed, %d skipped\n", ok, failed, skipped)
	return failed
}
