package plexbridge

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"novastream/config"
	"novastream/models"
)

const oldMachine = "00112233445566778899aabbccddeeff00112233"

// An existing link of the main server, someone's own account and the main
// server's own Plex account once more, all at the same time.
func TestOwnAccountsBesideTheMainServer(t *testing.T) {
	h := newHouse(t)
	h.Shutdown(context.Background())
	h.oldLink(oldMachine, 1)
	h.boot()
	_ = h.apply(func(c *config.PlexBridgeSettings) {
		c.Profiles = map[string]string{"1": "p1"}
		c.LocalNetworks, c.LocalProfileID = []string{"127.0.0.0/8"}, "p2"
	})
	main := h.Status()
	if main.MachineID != oldMachine || main.PlexTV == nil || !main.PlexTV.Linked {
		t.Fatalf("the existing link was not taken over: %+v", main)
	}
	mine, second := h.link("p3", 2), h.link("p1", 1)
	if mine.Port == second.Port || mine.Machine == second.Machine || mine.Machine == oldMachine {
		t.Fatalf("not servers of their own: %+v, %+v", mine, second)
	}
	h.tv.do(func() { h.tv.devices[mine.Machine].guests = []int{3} })
	if err := h.server.link.sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.own.mu.Lock()
	l := h.own.all["p3"].srv.link
	h.own.mu.Unlock()
	if err := l.sync(context.Background()); err != nil {
		t.Fatal(err)
	}

	mainToken, mineToken, secondToken := "srv-old", h.serverToken(mine.Machine), h.serverToken(second.Machine)
	for _, c := range []struct {
		what  string
		port  int
		token string
		want  int
	}{
		{"the main server's owner on the main server", h.ports[0], mainToken, 200},
		{"no sign-in on the main server", h.ports[0], "", 200},
		{"another server's token on the main server", h.ports[0], mineToken, 401},
		{"someone without a profile on the main server", h.ports[0], "acct-2", 401},
		{"the owner on the own server", mine.Port, mineToken, 200},
		{"the owner by the account's token", mine.Port, "acct-2", 200},
		{"no sign-in on an own server", mine.Port, "", 401},
		{"the main server's token on an own server", mine.Port, mainToken, 401},
		{"the main server's owner on an own server", mine.Port, "acct-1", 401},
		{"someone of the owner's Plex Home", mine.Port, "guest-3-" + mineToken, 401},
		{"the same by the account's token", mine.Port, "acct-3", 401},
		{"the profile's bridge token", mine.Port, "plex-p3", 200},
		{"another profile's bridge token", mine.Port, "plex-p1", 401},
		{"the main server's owner on their own server", second.Port, secondToken, 200},
		{"another own server's token", second.Port, mineToken, 401},
		{"a bridge token of the same account's other profile", second.Port, "plex-p2", 401},
	} {
		if code, _ := h.ask(c.port, c.token, "/library/sections"); code != c.want {
			t.Errorf("%s: %d, want %d", c.what, code, c.want)
		}
	}
	h.core.mu.Lock()
	for _, c := range h.core.callers {
		if c.Profile.ID == "p3" && c.Session.AccountID != "a2" || c.Profile.ID == "p1" && c.Session.AccountID != "a1" {
			t.Errorf("profile %s was asked for as account %s", c.Profile.ID, c.Session.AccountID)
		}
	}
	h.core.mu.Unlock()

	// Apps tell the servers apart.
	names := map[string]bool{}
	for port, machine := range map[int]string{h.ports[0]: oldMachine, mine.Port: mine.Machine, second.Port: second.Machine} {
		if _, body := h.ask(port, "", "/identity"); !strings.Contains(body, machine) {
			t.Errorf("port %d is not %s: %s", port, machine, body)
		}
	}
	for _, d := range []string{mine.Machine, second.Machine} {
		names[h.tv.device(d).name] = true
	}
	if !names["house (Three)"] || !names["house (One)"] {
		t.Errorf("names %v", names)
	}

	// What a profile keeps is the same on both of its servers: a rating from
	// before the update, and a new one.
	h.server.ids.num(filmGUID)
	film := "/library/metadata/" + text(h.server.ids.num(filmGUID))
	for port, token := range map[int]string{h.ports[0]: mainToken, second.Port: secondToken} {
		if _, body := h.ask(port, token, film); !strings.Contains(body, `"userRating":7`) {
			t.Errorf("rating on port %d: %s", port, body)
		}
	}
	if code, _ := h.ask(second.Port, secondToken, "/:/rate?rating=9&identifier=com.plexapp.plugins.library&key="+text(h.server.ids.num(filmGUID))); code != 200 {
		t.Fatalf("rate: %d", code)
	}
	if _, body := h.ask(h.ports[0], mainToken, film); !strings.Contains(body, `"userRating":9`) {
		t.Errorf("rating not seen on the main server: %s", body)
	}
	if _, body := h.ask(mine.Port, mineToken, film); strings.Contains(body, "userRating") {
		t.Errorf("another profile sees the rating: %s", body)
	}
}

// Changed titles are announced on every server of the profile, playbacks on
// the one they run on.
func TestNotificationsAcrossServers(t *testing.T) {
	e, a, b := newEvents(), &Server{}, &Server{}
	onA, leaveA := e.listen(a, "p1")
	defer leaveA()
	onB, leaveB := e.listen(b, "p1")
	defer leaveB()
	e.tell(nil, "p1", "timeline", "TimelineEntry", nil)
	e.tell(a, "p1", "playing", "PlaySessionStateNotification", nil)
	if len(onA.out) != 2 || len(onB.out) != 1 {
		t.Errorf("heard %d and %d", len(onA.out), len(onB.out))
	}
}

func TestOwnServersSurviveARestart(t *testing.T) {
	h := newHouse(t)
	mine := h.link("p3", 2)
	other := h.link("p1", 1)
	token := h.serverToken(mine.Machine)
	h.restart()
	for _, was := range []*own{mine, other} {
		now := h.entry(was.Profile)
		if now == nil || now.Machine != was.Machine || now.Port != was.Port || !now.up {
			t.Errorf("%s: %+v, was %+v", was.Profile, now, was)
		}
	}
	if code, _ := h.ask(mine.Port, token, "/library/sections"); code != 200 {
		t.Errorf("after the restart: %d", code)
	}
	if h.Status().PlexTV.Linked {
		t.Error("the main server was never linked")
	}
}

func TestSwitchingOwnAccountsOffAndOn(t *testing.T) {
	h := newHouse(t)
	mine := h.link("p3", 2)
	token := h.serverToken(mine.Machine)
	off := func(c *config.PlexBridgeSettings) { c.OwnAccounts = false }
	on := func(c *config.PlexBridgeSettings) { c.OwnAccounts = true }

	socket := h.socket(mine.Port, token)
	_ = h.apply(off)
	if _, err := socket.ReadByte(); err == nil {
		t.Error("an app's socket stayed open")
	}
	if code, _ := h.ask(mine.Port, token, "/identity"); code != -1 {
		t.Errorf("still answers: %d", code)
	}
	if code, _ := h.ask(h.ports[0], "", "/identity"); code != 200 {
		t.Errorf("the main server went with it: %d", code)
	}
	if s := h.Own("p3", "a2"); s.Available || !s.Linked || s.Running {
		t.Errorf("status while off: %+v", s)
	}
	if list := h.Status().Own; len(list) != 1 || list[0].State != "linked" || list[0].Running || list[0].Owner != "person2" {
		t.Errorf("the admin sees %+v", list)
	}
	if _, err := h.LinkOwn(context.Background(), "p1", "a1"); err == nil {
		t.Error("linking worked while off")
	}
	h.restart() // also off after a restart
	if h.tv.device(mine.Machine) == nil {
		t.Error("the link was lost")
	}
	_ = h.apply(on)
	if now := h.entry("p3"); now.Port != mine.Port || now.Machine != mine.Machine {
		t.Errorf("came back as %+v, was %+v", now, mine)
	}
	if code, _ := h.ask(mine.Port, token, "/library/sections"); code != 200 {
		t.Errorf("after switching on: %d", code)
	}
	// The bridge's own switch goes for all servers.
	_ = h.apply(func(c *config.PlexBridgeSettings) { c.Enabled = false })
	if code, _ := h.ask(mine.Port, token, "/identity"); code != -1 {
		t.Errorf("bridge off, own server answers: %d", code)
	}
	// While it is off a link can be removed all the same.
	if err := h.UnlinkOwn(context.Background(), "p3"); err != nil || h.tv.device(mine.Machine) != nil {
		t.Errorf("unlink while off: %v", err)
	}
}

// socket opens an app's notification socket.
func (h *house) socket(port int, token string) *bufio.Reader {
	h.t.Helper()
	c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(c, "GET /:/websockets/notifications HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: a\r\nX-Plex-Token: %s\r\n\r\n", token)
	r := bufio.NewReader(c)
	res, err := http.ReadResponse(r, nil)
	if err != nil || res.StatusCode != http.StatusSwitchingProtocols {
		h.t.Fatalf("socket: %v %v", res, err)
	}
	return r
}

func TestOwnServersMoveWithTheirPorts(t *testing.T) {
	h := newHouse(t)
	mine := h.link("p3", 2)
	next := freePorts(t, 1)
	_ = h.apply(func(c *config.PlexBridgeSettings) {
		c.OwnAccountPorts, c.PublishURLs = portList(next), []string{"http://192.0.2.1:32400", "http://192.0.2.1:32499"}
	})
	now := h.entry("p3")
	if now.Port != next[0] || !now.up || now.Machine != mine.Machine {
		t.Fatalf("moved to %+v", now)
	}
	want := fmt.Sprintf("http://192.0.2.1:%d", next[0])
	waitFor(t, "published at the new address", func() bool {
		p := h.tv.device(mine.Machine).published
		return len(p) == 1 && p[0] == want
	})
	// One port for two: the second stays without and says why.
	if _, err := h.LinkOwn(context.Background(), "p1", "a1"); err == nil || h.Own("p1", "a1").Error == "" {
		t.Errorf("a second link on one port: %v", err)
	}
	// The main server takes the port away: the own one waits, and moves on.
	_ = h.apply(func(c *config.PlexBridgeSettings) { c.Port = next[0] })
	if s := h.Status(); !s.Running || len(s.Own) != 1 || s.Own[0].Running || s.Own[0].Error == "" {
		t.Errorf("status %+v", s)
	}
}

func TestAPortThatIsTaken(t *testing.T) {
	h := newHouse(t)
	block := func(port int) net.Listener {
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	// A new link passes over it.
	l := block(h.ports[1])
	first, second := h.link("p3", 2), h.link("p1", 1)
	l.Close()
	if first.Port != h.ports[2] || second.Port != h.ports[3] {
		t.Fatalf("ports %d and %d", first.Port, second.Port)
	}
	// An existing one keeps its port and waits for it; the others run.
	h.Shutdown(context.Background())
	l = block(first.Port)
	h.boot()
	if e := h.entry("p3"); e.up || e.Port != first.Port || e.err == "" {
		t.Errorf("on a blocked port: %+v", e)
	}
	if e := h.entry("p1"); !e.up {
		t.Errorf("the other own server: %+v", e)
	}
	if !h.Status().Running {
		t.Error("the main server does not run")
	}
	l.Close()
	h.own.sweep(context.Background(), time.Now())
	if e := h.entry("p3"); !e.up || e.err != "" {
		t.Errorf("once the port is free: %+v", e)
	}
	// Nor does a main server that cannot start stop the own ones.
	h.Shutdown(context.Background())
	l = block(h.ports[0])
	defer l.Close()
	h.boot()
	if s := h.Status(); s.Running || s.Error == "" || len(s.Own) != 2 || !s.Own[0].Running || !s.Own[1].Running {
		t.Errorf("main port blocked: %+v", s)
	}
}

func TestALinkEndsWithItsProfile(t *testing.T) {
	for what, end := range map[string]func(*tenants){
		"profile deleted": func(p *tenants) { p.remove("p3") },
		"account deleted": func(p *tenants) { p.do(func() { delete(p.accounts, "a2") }) },
		"profile moved to another account": func(p *tenants) {
			p.do(func() { p.profiles[2].AccountID = "a1" })
		},
	} {
		t.Run(what, func(t *testing.T) {
			h := newHouse(t)
			mine, other := h.link("p3", 2), h.link("p1", 1)
			token := h.serverToken(mine.Machine)
			end(h.people)
			// Refused at once, not only when the server is gone.
			if code, _ := h.ask(mine.Port, token, "/library/sections"); code != 401 {
				t.Errorf("before the sweep: %d", code)
			}
			h.tv.do(func() { h.tv.down = true })
			h.own.sweep(context.Background(), time.Now())
			if code, _ := h.ask(mine.Port, token, "/identity"); code != -1 {
				t.Errorf("still answers: %d", code)
			}
			if list := h.Status().Own; len(list) != 2 || list[1].State != "parting" {
				t.Errorf("plex.tv away: %+v", list)
			}
			// plex.tv is told once it is back, also after a restart.
			h.restart()
			h.tv.do(func() { h.tv.down = false })
			h.own.sweep(context.Background(), time.Now())
			if h.tv.device(mine.Machine) != nil || h.entry("p3") != nil {
				t.Error("the link is still there")
			}
			if _, err := os.Stat(filepath.Join(h.dir, "plex_bridge", "own", mine.Machine)); !os.IsNotExist(err) {
				t.Errorf("its files are still there: %v", err)
			}
			if h.tv.device(other.Machine) == nil || !h.entry("p1").up {
				t.Error("another link went with it")
			}
		})
	}
}

// A list of profiles that could not be read ends no links.
func TestNoProfilesAtAllEndNoLinks(t *testing.T) {
	h := newHouse(t)
	mine := h.link("p3", 2)
	var all []models.User
	h.people.do(func() { all, h.people.profiles = h.people.profiles, nil })
	h.own.sweep(context.Background(), time.Now())
	h.people.do(func() { h.people.profiles = all })
	if e := h.entry("p3"); e == nil || e.Parting != nil || h.tv.device(mine.Machine) == nil {
		t.Errorf("link ended: %+v", e)
	}
}

func TestExpiredAccountsAreRefusedOnTheirOwnServer(t *testing.T) {
	h := newHouse(t)
	mine := h.link("p3", 2)
	token := h.serverToken(mine.Machine)
	h.people.do(func() { h.people.accounts["a2"] = true })
	if code, _ := h.ask(mine.Port, token, "/library/sections"); code != 401 {
		t.Errorf("expired: %d", code)
	}
	h.own.sweep(context.Background(), time.Now())
	h.people.do(func() { h.people.accounts["a2"] = false })
	if code, _ := h.ask(mine.Port, token, "/library/sections"); code != 200 {
		t.Errorf("extended again: %d", code)
	}
}

func TestUnlinkingAndLinkingAgain(t *testing.T) {
	h := newHouse(t)
	ctx := context.Background()
	mine := h.link("p3", 2)
	token := h.serverToken(mine.Machine)
	if _, err := h.LinkOwn(ctx, "p3", "a2"); err == nil {
		t.Error("linked twice")
	}
	if err := h.UnlinkOwn(ctx, "p3"); err != nil {
		t.Fatal(err)
	}
	if h.tv.device(mine.Machine) != nil || h.Own("p3", "a2").Linked || len(h.Status().Own) != 0 {
		t.Error("still linked")
	}
	if code, _ := h.ask(mine.Port, token, "/identity"); code != -1 {
		t.Errorf("still answers: %d", code)
	}
	// Another Plex account: the same server to plex.tv, whose limits on
	// certificates count by it.
	again := h.link("p3", 3)
	if again.Machine != mine.Machine {
		t.Error("a new identity for the same profile")
	}
	if code, _ := h.ask(again.Port, token, "/library/sections"); code != 401 {
		t.Errorf("the previous account's token: %d", code)
	}
	// With plex.tv away the link ends here, and there later. Until then the
	// profile cannot be linked anew.
	h.tv.do(func() { h.tv.down = true })
	if err := h.UnlinkOwn(ctx, "p3"); err != nil {
		t.Fatal(err)
	}
	if s := h.Own("p3", "a2"); s.Linked || s.Running {
		t.Errorf("unlinked while plex.tv was away: %+v", s)
	}
	if _, err := h.LinkOwn(ctx, "p3", "a2"); err == nil {
		t.Error("linked before plex.tv forgot the old link")
	}
	h.tv.do(func() { h.tv.down = false })
	h.link("p3", 2)
}

// The profile went to another account, whose user links it before the sweep.
func TestALinkIsNotInherited(t *testing.T) {
	h := newHouse(t)
	mine := h.link("p3", 2)
	h.people.do(func() { h.people.profiles[2].AccountID = "a1" })
	if s := h.Own("p3", "a1"); s.Linked || s.Owner != "" {
		t.Errorf("the new account sees the old link: %+v", s)
	}
	now := h.link("p3", 1)
	if now.Machine == mine.Machine || now.Account != "a1" || h.tv.device(mine.Machine) != nil {
		t.Errorf("linked anew as %+v, was %+v", now, mine)
	}
	if _, err := os.Stat(filepath.Join(h.dir, "plex_bridge", "own", mine.Machine)); !os.IsNotExist(err) {
		t.Errorf("the old identity's files: %v", err)
	}
}

func TestGivingUpWhileWaiting(t *testing.T) {
	h := newHouse(t)
	ctx := context.Background()
	page, err := h.LinkOwn(ctx, "p3", "a2")
	if err != nil {
		t.Fatal(err)
	}
	if s := h.Own("p3", "a2"); s.LinkURL != page || s.Linked {
		t.Errorf("waiting: %+v", s)
	}
	if again, err := h.LinkOwn(ctx, "p3", "a2"); err != nil || again != page {
		t.Errorf("asked again: %q, %v", again, err)
	}
	h.own.sweep(ctx, time.Now())
	if e := h.entry("p3"); !e.up {
		t.Error("the sweep stopped a server that waits")
	}
	if err := h.UnlinkOwn(ctx, "p3"); err != nil {
		t.Fatal(err)
	}
	if e := h.entry("p3"); e.up || e.Port != 0 || h.Own("p3", "a2").LinkURL != "" {
		t.Errorf("after giving up: %+v", e)
	}
	// An approval that comes too late links nothing.
	h.approve(page, 2)
	time.Sleep(1500 * time.Millisecond)
	if h.Own("p3", "a2").Linked {
		t.Error("linked after giving up")
	}
	h.tv.do(func() {
		if len(h.tv.devices) != 0 {
			t.Errorf("plex.tv lists %v", h.tv.devices)
		}
	})
	// plex.tv does not answer: no page, and the port is free again.
	h.tv.do(func() { h.tv.down = true })
	if _, err := h.LinkOwn(ctx, "p3", "a2"); err == nil {
		t.Error("a page without plex.tv")
	}
	if e := h.entry("p3"); e.up || e.Port != 0 {
		t.Errorf("after a failed start: %+v", e)
	}
}

// A list that cannot be read is not written over: it names links that exist.
func TestABrokenListIsKept(t *testing.T) {
	h := newHouse(t)
	h.link("p3", 2)
	h.Shutdown(context.Background())
	file := filepath.Join(h.dir, "plex_bridge", "own_accounts.json")
	if err := os.WriteFile(file, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.boot()
	if _, err := h.LinkOwn(context.Background(), "p1", "a1"); err == nil {
		t.Error("linked although the list is lost")
	}
	if raw, _ := os.ReadFile(file); string(raw) != "{" {
		t.Errorf("written over: %s", raw)
	}
	if !h.Status().Running {
		t.Error("the main server does not run")
	}
}

// Foreign entries of the list name no folder outside.
func TestTheListNamesNoOtherFolder(t *testing.T) {
	h := newHouse(t)
	h.Shutdown(context.Background())
	dir := filepath.Join(h.dir, "plex_bridge")
	if err := os.WriteFile(filepath.Join(dir, "own_accounts.json"), []byte(`[{"profile":"gone","account":"a1","machineId":"../../x"},{"profile":"gone2","account":"a1","machineId":""},null]`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.boot()
	h.own.sweep(context.Background(), time.Now())
	if _, err := os.Stat(filepath.Join(dir, "machine_id")); err != nil || len(h.own.all) != 0 {
		t.Errorf("%v, %v", err, h.own.all)
	}
}
