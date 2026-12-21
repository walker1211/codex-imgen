package cli

import (
	"testing"
	"time"
)

type stubMaintenanceRunner struct{ called chan struct{} }

func (s *stubMaintenanceRunner) RunOnce() error {
	select {
	case s.called <- struct{}{}:
	default:
	}
	return nil
}

func TestHTTPServerRunnerStartsMaintenanceLoop(t *testing.T) {
	stub := &stubMaintenanceRunner{called: make(chan struct{}, 1)}
	runner := HTTPServerRunner{Maintenance: stub, MaintenanceInterval: 10 * time.Millisecond}
	stop := make(chan struct{})
	defer close(stop)
	go runner.startMaintenance(stop)
	select {
	case <-stub.called:
	case <-time.After(2 * time.Second):
		t.Fatal("expected maintenance runner to be called")
	}
}
