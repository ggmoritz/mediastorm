package main

import (
	"context"
	"flag"
	"log"
	"net/http"

	"plexlab/internal/fakeplextv"
)

func init() {
	commands["plextv"] = command{"run the offline stand-in for plex.tv", func(ctx context.Context, args []string) error {
		fs := flag.NewFlagSet("plextv", flag.ExitOnError)
		listen := fs.String("listen", "127.0.0.1:32700", "address to listen on")
		pub := fs.String("pubsub", "", "host:port named as the event host (default: as asked)")
		fs.Parse(args)
		s, err := fakeplextv.New()
		if err != nil {
			return err
		}
		s.PubHost = *pub
		srv := &http.Server{Addr: *listen, Handler: s}
		go func() { <-ctx.Done(); srv.Close() }()
		log.Printf("plex.tv stand-in on http://%s", *listen)
		if err := srv.ListenAndServe(); err != http.ErrServerClosed {
			return err
		}
		return nil
	}}
}
