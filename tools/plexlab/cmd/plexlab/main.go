// Command plexlab is the test lab for the mediastorm Plex bridge. Run it
// without arguments for the list of subcommands; README.md explains the
// workflow.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sort"

	"plexlab/internal/media"
	"plexlab/internal/plex"
	"plexlab/internal/pms"
)

type command struct {
	help string
	run  func(ctx context.Context, args []string) error
}

var commands = map[string]command{
	"media":     {"generate the synthetic library", runMedia},
	"pms-setup": {"create the reference server's libraries and wait for the scan", runSetup},
}

func main() {
	log.SetFlags(log.Ltime)
	if len(os.Args) < 2 || commands[os.Args[1]].run == nil {
		fmt.Fprintln(os.Stderr, "usage: plexlab <command> [flags]")
		names := make([]string, 0, len(commands))
		for n := range commands {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			fmt.Fprintf(os.Stderr, "  %-12s %s\n", n, commands[n].help)
		}
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := commands[os.Args[1]].run(ctx, os.Args[2:]); err != nil {
		log.Fatalf("%s: %v", os.Args[1], err)
	}
}

// Reference is the lab's real Plex Media Server.
const reference = "http://127.0.0.1:32500"

func runSetup(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("pms-setup", flag.ExitOnError)
	url := fs.String("url", reference, "server")
	token := fs.String("token", os.Getenv("PLEXLAB_TOKEN"), "owner token (none while unclaimed)")
	tuner := fs.String("tuner", "", "also add the tuner at this address, e.g. http://host.docker.internal:32900")
	fs.Parse(args)
	app, _ := plex.AppByName("web")
	c := plex.New(*url, *token, app)
	if err := pms.Setup(ctx, c, log.Printf); err != nil || *tuner == "" {
		return err
	}
	return pms.AddTuner(ctx, c, *tuner)
}

func runMedia(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("media", flag.ExitOnError)
	out := fs.String("out", "lab/media", "library root")
	ffmpeg := fs.String("ffmpeg", "ffmpeg", "ffmpeg binary")
	list := fs.Bool("list", false, "only list the files and what they test")
	fs.Parse(args)
	lib := media.Library()
	if *list {
		for _, s := range lib {
			fmt.Printf("%s\n    %s\n", s.Path, s.Why)
		}
		return nil
	}
	return media.Generate(ctx, *ffmpeg, *out, lib, log.Printf)
}
