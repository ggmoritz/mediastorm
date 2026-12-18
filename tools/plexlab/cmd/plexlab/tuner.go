package main

import (
	"context"
	"flag"
	"log"
	"net/http"

	"plexlab/internal/tuner"
)

func init() {
	commands["tuner"] = command{"run a simulated network tuner with a guide", func(ctx context.Context, args []string) error {
		fs := flag.NewFlagSet("tuner", flag.ExitOnError)
		listen := fs.String("listen", "127.0.0.1:32900", "address to listen on")
		base := fs.String("base", "http://host.docker.internal:32900", "its address as the server under test reaches it")
		fs.Parse(args)
		srv := &http.Server{Addr: *listen, Handler: (&tuner.Server{Base: *base}).Handler()}
		go func() { <-ctx.Done(); srv.Close() }()
		log.Printf("tuner on http://%s, guide at %s/epg.xml", *listen, *base)
		if err := srv.ListenAndServe(); err != http.ErrServerClosed {
			return err
		}
		return nil
	}}
}
