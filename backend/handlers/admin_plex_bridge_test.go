package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorilla/mux"

	"novastream/config"
	"novastream/models"
)

type fakePlexBridge struct {
	applied []config.PlexBridgeSettings
	removed []string
	err     error
}

func (f *fakePlexBridge) Apply(cfg config.PlexBridgeSettings) error {
	f.applied = append(f.applied, cfg)
	return nil
}
func (f *fakePlexBridge) Status() PlexBridgeStatus {
	return PlexBridgeStatus{Own: []string{"p1"}}
}
func (f *fakePlexBridge) Link() (string, error)               { return "", nil }
func (f *fakePlexBridge) Claim(context.Context, string) error { return nil }
func (f *fakePlexBridge) Unlink(context.Context) error        { return nil }
func (f *fakePlexBridge) Sync(context.Context) error          { return nil }
func (f *fakePlexBridge) UnlinkOwn(_ context.Context, profile string) error {
	f.removed = append(f.removed, profile)
	return f.err
}

type plexBridgeUsers struct{}

func (plexBridgeUsers) Get(id string) (models.User, bool) { return models.User{ID: id}, id == "p1" }

func TestPlexBridgeAdminOwnAccountPorts(t *testing.T) {
	mgr := config.NewManager(filepath.Join(t.TempDir(), "settings.json"))
	cur, err := mgr.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cur.PlexBridge.OwnAccounts {
		t.Fatal("own accounts are on without the admin's doing")
	}
	ctrl := &fakePlexBridge{}
	admin := NewPlexBridgeAdmin(mgr, ctrl, plexBridgeUsers{})
	put := func(s config.PlexBridgeSettings) *httptest.ResponseRecorder {
		body, _ := json.Marshal(s)
		rec := httptest.NewRecorder()
		admin.Put(rec, httptest.NewRequest(http.MethodPut, "/admin/api/plex-bridge", bytes.NewReader(body)))
		return rec
	}
	for ports, says := range map[string]string{
		"32420-":      "ports for own accounts",
		"70000":       "ports for own accounts",
		"32400":       "besides the main one", // the main server's
		"8090-8100":   "8096",                 // the Jellyfin bridge's
		"1-65535":     "ports for own accounts",
		"7770-7780":   "7777", // mediastorm's own
		"32429-32420": "ports for own accounts",
	} {
		rec := put(config.PlexBridgeSettings{Enabled: true, OwnAccounts: true, OwnAccountPorts: ports})
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), says) {
			t.Errorf("ports %q: %d %s", ports, rec.Code, rec.Body.String())
		}
	}
	if len(ctrl.applied) != 0 {
		t.Fatalf("refused settings were applied: %+v", ctrl.applied)
	}
	if rec := put(config.PlexBridgeSettings{Enabled: true, OwnAccounts: true, OwnAccountPorts: " 32420-32421, 32440 "}); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"own":["p1"]`) {
		t.Fatalf("put = %d %s", rec.Code, rec.Body.String())
	}
	saved, _ := mgr.Load()
	if len(ctrl.applied) != 1 || !ctrl.applied[0].OwnAccounts || !saved.PlexBridge.OwnAccounts || saved.PlexBridge.OwnAccountPorts != "32420-32421, 32440" {
		t.Fatalf("applied %+v, saved %+v", ctrl.applied, saved.PlexBridge)
	}
	// Nor can the Jellyfin bridge move there afterwards.
	jellyfin := &fakeBridgeController{}
	move := func(port int) int {
		body, _ := json.Marshal(config.JellyfinBridgeSettings{Port: port})
		rec := httptest.NewRecorder()
		NewJellyfinBridgeAdmin(mgr, jellyfin).Put(rec, httptest.NewRequest(http.MethodPut, "/admin/api/jellyfin-bridge", bytes.NewReader(body)))
		return rec.Code
	}
	if code := move(32440); code != http.StatusBadRequest || len(jellyfin.applied) != 0 {
		t.Errorf("the Jellyfin bridge on a port for own accounts: %d", code)
	}
	if code := move(32441); code != http.StatusOK {
		t.Errorf("the Jellyfin bridge beside them: %d", code)
	}
}

func TestPlexBridgeAdminRemovesAnOwnAccount(t *testing.T) {
	ctrl := &fakePlexBridge{}
	admin := NewPlexBridgeAdmin(config.NewManager(filepath.Join(t.TempDir(), "settings.json")), ctrl, plexBridgeUsers{})
	router := mux.NewRouter()
	router.HandleFunc("/admin/api/plex-bridge/own/{profileID}", admin.UnlinkOwn).Methods(http.MethodDelete)
	remove := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/admin/api/plex-bridge/own/p1", nil))
		return rec
	}
	if rec := remove(); rec.Code != http.StatusOK || len(ctrl.removed) != 1 || ctrl.removed[0] != "p1" {
		t.Fatalf("remove = %d %s, removed %v", rec.Code, rec.Body.String(), ctrl.removed)
	}
	ctrl.err = errors.New("not linked")
	if rec := remove(); rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), "not linked") {
		t.Fatalf("remove = %d %s", rec.Code, rec.Body.String())
	}
}
