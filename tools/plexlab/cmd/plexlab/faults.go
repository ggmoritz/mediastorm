package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"

	"plexlab/internal/faults"
	"plexlab/internal/flows"
	"plexlab/internal/plex"
	"plexlab/internal/record"
	"plexlab/internal/tree"
)

func init() {
	commands["faults"] = command{"check that the flows notice known mistakes", runFaults}
	commands["record"] = command{"record an app's traffic to a server", runRecord}
}

func runFaults(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("faults", flag.ExitOnError)
	url := fs.String("url", reference, "correct server")
	token := fs.String("token", os.Getenv("PLEXLAB_TOKEN"), "token")
	apps := fs.String("app", "web,androidtv", "apps to run with (one JSON, one XML)")
	only := fs.String("flow", "", "only faults of these flows")
	fs.Parse(args)
	missed := 0
	for _, f := range faults.All {
		if want := split(*only); len(want) > 0 && !slices.Contains(want, f.Flow) {
			continue
		}
		h, err := faults.Proxy(*url, f)
		if err != nil {
			return err
		}
		srv := httptest.NewServer(h)
		for _, app := range split(*apps) {
			if a, _ := plex.AppByName(app); f.JSON && !a.JSON {
				continue
			}
			res := flows.Run(ctx, srv.URL, *token, flows.Options{Flows: []string{f.Flow}, Apps: []string{app}}, func(string, ...any) {})
			state, first := "MISSED", ""
			for _, r := range res {
				if r.Skipped {
					state = "skipped"
				}
				if !r.OK {
					state, first = "caught", r.ID+" "+r.Msg
					break
				}
			}
			if state == "MISSED" {
				missed++
			}
			fmt.Printf("%-8s %-24s %-10s %.140s\n", state, f.Name, app, first)
		}
		srv.Close()
	}
	if missed > 0 {
		return fmt.Errorf("%d faults went unnoticed", missed)
	}
	return nil
}

func runRecord(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("record", flag.ExitOnError)
	up := fs.String("upstream", reference, "server behind the proxy")
	listen := fs.String("listen", "127.0.0.1:32600", "address to listen on")
	out := fs.String("out", "lab/recordings/latest", "directory for the recording")
	plextv := fs.String("tls-from", "", "serve TLS with a plex.direct certificate of this plex.tv stand-in")
	fs.Parse(args)
	p, err := record.New(*up, *out)
	if err != nil {
		return err
	}
	srv := &http.Server{Addr: *listen, Handler: p}
	go func() { <-ctx.Done(); srv.Close() }()
	serve := srv.ListenAndServe
	if *plextv != "" {
		cert, err := labCertificate(ctx, *up, *plextv)
		if err != nil {
			return err
		}
		// HTTP/1.1 only: websockets need it.
		srv.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"http/1.1"}}
		srv.TLSNextProto = map[string]func(*http.Server, *tls.Conn, http.Handler){}
		serve = func() error { return srv.ListenAndServeTLS("", "") }
	}
	log.Printf("recording %s -> %s into %s", *listen, *up, *out)
	if err := serve(); err != http.ErrServerClosed {
		return err
	}
	return p.Close()
}

// labCertificate gets a certificate for the server behind the proxy.
func labCertificate(ctx context.Context, server, plextv string) (tls.Certificate, error) {
	r, err := plex.New(server, "", plex.Apps[0]).Get(ctx, "/identity", nil)
	if err != nil {
		return tls.Certificate{}, err
	}
	n, err := tree.Parse(r.Body)
	if err != nil {
		return tls.Certificate{}, err
	}
	res, err := http.Get(plextv + "/_lab/certificate?machine=" + n.Str("machineIdentifier"))
	if err != nil {
		return tls.Certificate{}, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.X509KeyPair(b, b)
}
