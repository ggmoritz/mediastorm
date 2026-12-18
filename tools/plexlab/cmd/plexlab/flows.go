package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	"plexlab/internal/flows"
)

func init() {
	commands["flows"] = command{"play through what apps do and check the result", runFlows}
}

func runFlows(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("flows", flag.ExitOnError)
	url := fs.String("url", reference, "server under test")
	token := fs.String("token", os.Getenv("PLEXLAB_TOKEN"), "token")
	only := fs.String("flow", "", "comma-separated flows (default: all)")
	apps := fs.String("app", "", "comma-separated apps (default: all)")
	list := fs.Bool("list", false, "only list the flows")
	fs.Parse(args)
	if *list {
		for _, f := range flows.All {
			fmt.Printf("%-12s %s\n", f.Name, f.Help)
		}
		return nil
	}
	res := flows.Run(ctx, *url, *token, flows.Options{Flows: split(*only), Apps: split(*apps)}, log.Printf)
	if n := flows.Report(res, func(f string, a ...any) { fmt.Printf(f, a...) }); n > 0 {
		return fmt.Errorf("%d checks failed", n)
	}
	return nil
}

func split(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}
