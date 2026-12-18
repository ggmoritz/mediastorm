package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"plexlab/internal/android"
)

func init() {
	commands["screen"] = command{"show an emulator in the browser, to sign in by hand", runScreen}
}

const screenPage = `<!doctype html><meta charset="utf-8"><title>plexlab %s</title>
<style>body{margin:0;background:#222;color:#ddd;font:14px sans-serif;display:flex;gap:16px}img{height:100vh;max-width:75vw;object-fit:contain;cursor:pointer;user-select:none}aside{padding:16px 0;width:240px}button,input{font:inherit;padding:6px;margin:3px 0}input{width:210px}</style>
<img id="s" draggable="false"><aside><p><b>%s</b></p><p>Ins Bild klicken = tippen, ziehen = wischen.</p>
<p><input id="t" type="password" autocomplete="off" placeholder="Text eingeben, dann Enter"><br><label><input type="checkbox" style="width:auto" onchange="t.type=this.checked?'text':'password'"> Text anzeigen</label></p><p id="m" style="color:#f88"></p>
<p><button data-k="ENTER">Enter</button> <button data-k="TAB">Tab</button> <button data-k="DEL">Löschen</button><br><button data-k="BACK">Zurück</button> <button data-k="HOME">Start</button><br><button data-k="DPAD_UP">↑</button> <button data-k="DPAD_DOWN">↓</button> <button data-k="DPAD_LEFT">←</button> <button data-k="DPAD_RIGHT">→</button> <button data-k="DPAD_CENTER">OK</button></p>
<p>Alles bleibt auf diesem PC, Eingaben werden nicht gespeichert.</p></aside>
<script>
const s=document.getElementById('s'),t=document.getElementById('t');let a;
const send=b=>fetch('/do',{method:'POST',headers:{'Content-Type':'application/json','X-Lab':'1'},body:JSON.stringify(b)});
const at=e=>{const r=s.getBoundingClientRect(),k=Math.min(r.width/s.naturalWidth,r.height/s.naturalHeight);return[Math.round((e.clientX-r.left-(r.width-s.naturalWidth*k)/2)/k),Math.round((e.clientY-r.top-(r.height-s.naturalHeight*k)/2)/k)]};
s.onmousedown=e=>a=at(e);s.onmouseup=e=>{const b=at(e);if(a)send({from:a,to:b});a=null};
t.onkeydown=async e=>{if(e.key==='Enter'){const r=await send({text:t.value});t.value='';document.getElementById('m').textContent=r.ok?'':'Nicht übertragen. Umlaute und andere Sonderbuchstaben bitte über die Bildschirmtastatur eingeben.'}};
document.querySelectorAll('[data-k]').forEach(b=>b.onclick=()=>send({key:b.dataset.k}));
(async()=>{for(;;){try{const r=await fetch('/png?'+Date.now());if(r.ok){const u=URL.createObjectURL(await r.blob());await new Promise(f=>{s.onload=s.onerror=f;s.src=u});URL.revokeObjectURL(u)}}catch{}await new Promise(r=>setTimeout(r,200))}})();
</script>`

func runScreen(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("screen", flag.ExitOnError)
	name := fs.String("device", "phone", "phone or tv")
	listen := fs.String("listen", "127.0.0.1:32800", "address to listen on (this computer only)")
	fs.Parse(args)
	host, _, err := net.SplitHostPort(*listen)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("-listen must be a loopback address: people type passwords here")
	}
	d := android.Open(*name)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, screenPage, *name, *name)
	})
	mux.HandleFunc("GET /png", func(w http.ResponseWriter, r *http.Request) {
		b, err := d.PNG(r.Context())
		if err != nil {
			http.Error(w, "no picture", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(b)
	})
	mux.HandleFunc("POST /do", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			From, To  []int
			Text, Key string
		}
		// The header keeps other web pages from sending input.
		if r.Header.Get("X-Lab") != "1" || json.NewDecoder(r.Body).Decode(&in) != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		c, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		var err error
		switch {
		case in.Text != "":
			err = d.Type(c, in.Text)
		case in.Key != "":
			err = d.Key(c, in.Key)
		case len(in.From) == 2 && len(in.To) == 2:
			if abs(in.From[0]-in.To[0])+abs(in.From[1]-in.To[1]) < 25 {
				err = d.Tap(c, in.To[0], in.To[1])
			} else {
				err = d.Swipe(c, in.From[0], in.From[1], in.To[0], in.To[1])
			}
		}
		if err != nil {
			http.Error(w, "input failed", http.StatusBadGateway)
		}
	})
	srv := &http.Server{Addr: *listen, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Refuse foreign host names that resolve to this computer.
		if h, _, _ := strings.Cut(r.Host, ":"); h != "127.0.0.1" && h != "localhost" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})}
	go func() { <-ctx.Done(); srv.Close() }()
	log.Printf("%s: http://%s", *name, *listen)
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		return err
	}
	return nil
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
