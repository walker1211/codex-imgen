package cli

import (
	"errors"
	"net"
	"net/http"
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

func TestStartupRecoveryRequiresSuccessfulBind(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal("local test listener unavailable")
	}
	defer ln.Close()
	called := false
	startupErr := errors.New("startup failed")
	runner := HTTPServerRunner{Server: &http.Server{Addr: ln.Addr().String()}, OnStart: func() error { called = true; return startupErr }}
	if err := runner.Run(); err == nil || called {
		t.Fatal("failed launch ran reconciliation")
	}
	runner.Server.Addr = "127.0.0.1:0"
	if err := runner.Run(); !errors.Is(err, startupErr) || !called {
		t.Fatal("startup skipped recovery failure")
	}
}

func TestBindErrorNeverExposesTarget(t *testing.T) {
	r := HTTPServerRunner{Server: &http.Server{Addr: "invalid-private-target"}}
	if err := r.Run(); err == nil || err.Error() != "service listener unavailable" {
		t.Fatal("unsafe listener failure")
	}
}
