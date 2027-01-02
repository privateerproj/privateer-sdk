package shared

import (
	"errors"
	"io"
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

// serveTo makes the process's stdout and stderr a pipe, as go-plugin does, and
// returns the end a harness reads.
func serveTo(t *testing.T) (harness *os.File) {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = write, write
	t.Cleanup(func() {
		os.Stdout, os.Stderr = stdout, stderr
		_, _ = read.Close(), write.Close()
	})
	return read
}

// Everything a run writes has reached the harness's pipe when Start returns,
// and the process has its own stdout back.
func TestHostBound_PassesOutputOn(t *testing.T) {
	harness := serveTo(t)
	served := os.Stdout
	h, _ := newHostBound(t, func() (int, error) {
		_, err := os.Stdout.WriteString("last line")
		return TestPass, err
	})
	if code, err := h.Start(); code != TestPass || err != nil {
		t.Fatalf("Start = %d, %v", code, err)
	}
	if os.Stdout != served {
		t.Error("stdout was not restored after the run")
	}
	_ = served.Close()
	if got, err := io.ReadAll(harness); string(got) != "last line" {
		t.Errorf("the harness got %q (%v)", got, err)
	}
}

// A subprocess that keeps the run's output open does not hold up the result.
func TestOutputRelay_FinishDoesNotWaitForASubprocess(t *testing.T) {
	_, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	relay := &outputRelay{run: write, done: make(chan struct{})} // done never closes
	start := time.Now()
	relay.finish()
	if took := time.Since(start); took > 5*flushWait {
		t.Errorf("finish took %s", took)
	}
}

// A run in progress is interrupted but not cut off, a write that blocked on the
// harness goes through, even on a descriptor in blocking mode, and the process
// exits only once the run has stopped.
func TestHostBound_RunningStopsFirst(t *testing.T) {
	serveTo(t) // nothing reads it
	writing, unblocked, finish := make(chan struct{}), make(chan error, 1), make(chan struct{})
	h, exits := newHostBound(t, func() (int, error) {
		_ = os.Stderr.Fd() // as handing it to a subprocess does
		close(writing)
		_, err := os.Stderr.Write(make([]byte, 4<<20)) // more than the pipes hold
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
		if err != nil {
			t.Errorf("the run's output is no longer writable: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the plugin is still blocked writing to a harness that is gone")
	}
	wantNoExit(t, exits, "before the run could revert its changes")
	close(finish)
	<-returned
	wantAborted(t, exits)
}
