package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"plexlab/internal/compare"
	"plexlab/internal/plex"
	"plexlab/internal/schema"
)

func init() {
	commands["compare"] = command{"compare a server's answers with the real server's", runCompare}
}

func runCompare(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("compare", flag.ExitOnError)
	refURL := fs.String("reference", reference, "real server")
	refToken := fs.String("reference-token", os.Getenv("PLEXLAB_TOKEN"), "token for the real server")
	url := fs.String("url", "", "server under test (required)")
	token := fs.String("token", "", "token for the server under test")
	recs := fs.String("recordings", "", "comma-separated recordings to replay as well")
	allow := fs.String("allow", "allow.txt", "allowlist")
	fs.Parse(args)
	if *url == "" {
		return fmt.Errorf("-url is required")
	}
	spec, err := schema.Load("spec/openapi.json")
	if err != nil {
		return err
	}
	client := func(base, token string) func(string) *plex.Client {
		return func(app string) *plex.Client {
			a, err := plex.AppByName(app)
			if err != nil {
				a = plex.Apps[0]
			}
			return plex.New(base, token, a)
		}
	}
	ref, got := client(*refURL, *refToken), client(*url, *token)
	m, err := compare.NewMap(ctx, ref("web"), got("web"))
	if err != nil {
		return err
	}
	reqs := compare.Builtin(m)
	for _, dir := range split(*recs) {
		more, err := compare.FromRecording(dir)
		if err != nil {
			return err
		}
		reqs = append(reqs, more...)
	}
	issues, n, err := compare.Run(ctx, ref, got, m, reqs, spec)
	if err != nil {
		return err
	}
	rest, stale, err := compare.Allow(issues, *allow)
	if err != nil {
		return err
	}
	last := ""
	for _, i := range rest {
		if i.Request != last {
			fmt.Println(i.Request)
			last = i.Request
		}
		fmt.Printf("    %-70s %s [%s]\n", i.ID, i.Msg, strings.Join(i.Apps, ","))
	}
	for _, s := range stale {
		fmt.Println("stale allowlist line:", s)
	}
	fmt.Printf("%d requests compared, %d differences, %d allowed\n", n, len(rest), len(issues)-len(rest))
	if len(rest) > 0 {
		return fmt.Errorf("%d differences", len(rest))
	}
	return nil
}
