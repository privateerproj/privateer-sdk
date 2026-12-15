package shared

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/privateerproj/privateer-sdk/internal/interrupt"
)

type startFunc func() (int, error)

func (f startFunc) Start() (int, error) { return f() }

// newHostBound serves impl and records the codes it exits with.
func newHostBound(t *testing.T, impl startFunc) (*hostBound, chan int) {
	t.Helper()
	exits := make(chan int, 4)
	return &hostBound{impl: impl, exit: func(code int) { exits <- code }}, exits
}

func wantNoExit(t *testing.T, exits chan int, when string) {
	t.Helper()
	select {
	case code := <-exits:
		t.Fatalf("exited with %d %s", code, when)
	default:
	}
}

func wantAborted(t *testing.T, exits chan int) {
	t.Helper()
	select {
	case code := <-exits:
		if code != Aborted {
			t.Errorf("exited with %d, want Aborted", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("never exited")
	}
}

func TestHostBound_PassesTheRunThrough(t *testing.T) {
	failure := errors.New("step failed")
	h, exits := newHostBound(t, func() (int, error) { return TestFail, failure })
	if code, err := h.Start(); code != TestFail || !errors.Is(err, failure) {
		t.Errorf("Start = %d, %v; want the plugin's own result", code, err)
	}
	wantNoExit(t, exits, "after an ordinary run")
}

func TestHostBound_IdleExitsAndRefusesARun(t *testing.T) {
	ran := false
	h, exits := newHostBound(t, func() (int, error) { ran = true; return TestPass, nil })
	h.hostGone()
	wantAborted(t, exits)

	if code, err := h.Start(); code != Aborted || !errors.Is(err, errHostGone) {
		t.Errorf("Start = %d, %v; want Aborted because the harness is gone", code, err)
	}
	if ran {
		t.Error("the plugin ran after its harness exited")
	}
}

// A run in progress is interrupted but not cut off, a write that blocked on the
// harness returns, and the process exits only once the run has stopped.
func TestHostBound_RunningStopsFirst(t *testing.T) {
	unread, output, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unread.Close() })
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = output, output
	t.Cleanup(func() { os.Stdout, os.Stderr = stdout, stderr })

	writing, unblocked, finish := make(chan struct{}), make(chan error, 1), make(chan struct{})
	h, exits := newHostBound(t, func() (int, error) {
		close(writing)
		_, err := output.Write(make([]byte, 4<<20)) // more than a pipe holds
		unblocked <- err
		<-finish
		return TestPass, nil
	})
	returned := make(chan struct{})
	go func() { defer close(returned); _, _ = h.Start() }()
	<-writing
	select {
	case err := <-unblocked:
		t.Fatalf("the write did not block: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	h.hostGone()
	if !interrupt.Received() {
		t.Error("the run was not told to stop")
	}
	select {
	case err := <-unblocked:
		if err == nil {
			t.Error("a write nobody can read succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the plugin is still blocked writing to a harness that is gone")
	}
	wantNoExit(t, exits, "before the run could revert its changes")
	close(finish)
	<-returned
	wantAborted(t, exits)
}
