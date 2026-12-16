package handlers

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"

	"novastream/config"
	"novastream/models"
)

// PlexBridgeStatus is the bridge listener's state.
type PlexBridgeStatus struct {
	Running   bool   `json:"running"`
	Port      int    `json:"port,omitempty"`
	MachineID string `json:"machineId,omitempty"`
	Error     string `json:"error,omitempty"`
}

// PlexBridgeController starts and stops the bridge.
type PlexBridgeController interface {
	Apply(config.PlexBridgeSettings) error
	Status() PlexBridgeStatus
}

// PlexBridgeAdmin serves the Plex bridge's settings and whether it runs.
// Saving applies at once.
type PlexBridgeAdmin struct {
	cfg   *config.Manager
	ctrl  PlexBridgeController
	users interface {
		Get(id string) (models.User, bool)
	}
}

func NewPlexBridgeAdmin(cfg *config.Manager, ctrl PlexBridgeController, users interface {
	Get(id string) (models.User, bool)
}) *PlexBridgeAdmin {
	return &PlexBridgeAdmin{cfg: cfg, ctrl: ctrl, users: users}
}

func (a *PlexBridgeAdmin) write(w http.ResponseWriter, s config.PlexBridgeSettings) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"settings": s, "status": a.ctrl.Status()})
}

// Get returns the bridge settings and its status.
func (a *PlexBridgeAdmin) Get(w http.ResponseWriter, r *http.Request) {
	s, err := a.cfg.Load()
	if err != nil {
		writeBridgeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.write(w, s.PlexBridge)
}

// Put saves the bridge settings and starts, stops or restarts the bridge.
func (a *PlexBridgeAdmin) Put(w http.ResponseWriter, r *http.Request) {
	var in config.PlexBridgeSettings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
		writeBridgeError(w, http.StatusBadRequest, "invalid settings: "+err.Error())
		return
	}
	if in.Port == 0 {
		in.Port = config.DefaultPlexBridgePort
	}
	if in.Port < 1 || in.Port > 65535 {
		writeBridgeError(w, http.StatusBadRequest, "port must be between 1 and 65535")
		return
	}
	in.Host = strings.TrimSpace(in.Host)
	in.ServerName = strings.TrimSpace(in.ServerName)
	in.LocalProfileID = strings.TrimSpace(in.LocalProfileID)
	networks := []string{}
	for _, n := range in.LocalNetworks {
		if n = strings.TrimSpace(n); n == "" {
			continue
		}
		if _, _, err := net.ParseCIDR(n); err != nil && net.ParseIP(n) == nil {
			writeBridgeError(w, http.StatusBadRequest, "not an address or network: "+n)
			return
		}
		networks = append(networks, n)
	}
	in.LocalNetworks = networks
	if in.LocalProfileID != "" {
		if _, ok := a.users.Get(in.LocalProfileID); !ok {
			writeBridgeError(w, http.StatusBadRequest, "unknown profile")
			return
		}
	}
	if err := a.cfg.Update(func(s *config.Settings) error {
		s.PlexBridge = in
		return nil
	}); err != nil {
		writeBridgeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// A listener that cannot start (port in use) is reported in the status;
	// the settings stay saved.
	_ = a.ctrl.Apply(in)
	a.write(w, in)
}
