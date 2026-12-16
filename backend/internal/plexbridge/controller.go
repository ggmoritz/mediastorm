package plexbridge

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"novastream/config"
)

// Controller runs the bridge while it is enabled.
type Controller struct {
	mu      sync.Mutex
	deps    *Deps
	server  *Server
	running config.PlexBridgeSettings
	lastErr error
}

// Status describes the bridge for the admin page.
type Status struct {
	Running   bool   `json:"running"`
	Port      int    `json:"port,omitempty"`
	MachineID string `json:"machineId,omitempty"`
	Error     string `json:"error,omitempty"`
}

// NewController returns a controller that starts nothing until Configure.
func NewController() *Controller { return &Controller{} }

// Configure hands the controller mediastorm's services.
func (c *Controller) Configure(deps Deps) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deps = &deps
}

// Apply starts, stops or restarts the bridge for cfg. Only the address needs
// a restart; everything else is read live.
func (c *Controller) Apply(cfg config.PlexBridgeSettings) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.deps == nil {
		return errors.New("plex bridge is not configured yet")
	}
	if c.server != nil && (!cfg.Enabled || cfg.Host != c.running.Host || cfg.Port != c.running.Port) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		c.stopLocked(ctx)
		cancel()
	}
	c.lastErr = nil
	if !cfg.Enabled || c.server != nil {
		return nil
	}
	id, err := EnsureMachineID(c.deps.CacheDir)
	if err != nil {
		// Apps would see a new server after every restart.
		log.Printf("[plex-bridge] could not persist machine id: %v", err)
	}
	srv := New(*c.deps, cfg, id)
	if err := srv.Start(); err != nil {
		_ = srv.Shutdown(context.Background())
		c.lastErr = err
		log.Printf("[plex-bridge] not started: %v", err)
		return err
	}
	c.server, c.running = srv, cfg
	return nil
}

func (c *Controller) stopLocked(ctx context.Context) {
	if err := c.server.Shutdown(ctx); err != nil {
		log.Printf("[plex-bridge] shutdown: %v", err)
	}
	c.server = nil
	log.Printf("[plex-bridge] stopped")
}

// Status reports whether the bridge runs and why it does not.
func (c *Controller) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	var st Status
	if c.server != nil {
		st.Running, st.Port, st.MachineID = true, c.server.port(), c.server.machineID
	}
	if c.lastErr != nil {
		st.Error = c.lastErr.Error()
	}
	return st
}

// Shutdown stops the bridge (mediastorm shutting down).
func (c *Controller) Shutdown(ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.server != nil {
		c.stopLocked(ctx)
	}
}
