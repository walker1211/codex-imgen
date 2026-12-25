package cli

import (
	"errors"
	"net"
	"net/http"
	"time"
)

type MaintenanceRunner interface {
	RunOnce() error
}

type HTTPServerRunner struct {
	Server              *http.Server
	OnStart             func() error
	Maintenance         MaintenanceRunner
	MaintenanceInterval time.Duration
}

func (r HTTPServerRunner) Run() error {
	// A second launch that fails to bind must not touch the running service's jobs.
	listener, err := net.Listen("tcp", r.Server.Addr)
	if err != nil {
		return errors.New("service listener unavailable")
	}
	if r.OnStart != nil {
		if err := r.OnStart(); err != nil {
			_ = listener.Close()
			return err
		}
	}
	stop := make(chan struct{})
	defer close(stop)
	if r.Maintenance != nil && r.MaintenanceInterval > 0 {
		go r.startMaintenance(stop)
	}
	if err := r.Server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return errors.New("service stopped unexpectedly")
	}
	return http.ErrServerClosed
}

func (r HTTPServerRunner) startMaintenance(stop <-chan struct{}) {
	ticker := time.NewTicker(r.MaintenanceInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			_ = r.Maintenance.RunOnce()
		case <-stop:
			return
		}
	}
}
