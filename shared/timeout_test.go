package shared

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStartWithin(t *testing.T) {
	t.Run("no timeout runs start inline", func(t *testing.T) {
		stopped := false
		code, err, timedOut := StartWithin(func() (int, error) {
			time.Sleep(20 * time.Millisecond)
			return TestFail, errors.New("plugin error")
		}, 0, func() { stopped = true })
		if code != TestFail || err == nil || err.Error() != "plugin error" || timedOut || stopped {
			t.Errorf("got %d, %v, timedOut %v, stopped %v", code, err, timedOut, stopped)
		}
	})
	t.Run("a negative timeout is no limit", func(t *testing.T) {
		code, _, timedOut := StartWithin(func() (int, error) { return TestPass, nil }, -time.Second, func() { t.Error("stopped") })
		if code != TestPass || timedOut {
			t.Errorf("got %d, timedOut %v", code, timedOut)
		}
	})
	t.Run("finishing in time returns the plugin's result", func(t *testing.T) {
		var stops atomic.Int32
		code, err, timedOut := StartWithin(func() (int, error) { return TestFail, nil }, time.Second, func() { stops.Add(1) })
		if code != TestFail || err != nil || timedOut || stops.Load() != 0 {
			t.Errorf("got %d, %v, timedOut %v, stops %d", code, err, timedOut, stops.Load())
		}
	})
	t.Run("running past the timeout stops the plugin", func(t *testing.T) {
		release := make(chan struct{})
		var stops atomic.Int32
		start := time.Now()
		code, err, timedOut := StartWithin(func() (int, error) {
			<-release // a plugin that returns only once stopped
			return TestPass, nil
		}, 50*time.Millisecond, func() {
			stops.Add(1)
			close(release)
		})
		if !timedOut || code != InternalError || stops.Load() != 1 {
			t.Fatalf("got %d, timedOut %v, stops %d", code, timedOut, stops.Load())
		}
		if err == nil || !strings.Contains(err.Error(), "did not finish within 50ms, so pvtr stopped it") || !strings.Contains(err.Error(), "not reverted") {
			t.Errorf("err = %v", err)
		}
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("took %s", took)
		}
	})
	t.Run("a plugin that ignores the stop does not hold the run", func(t *testing.T) {
		prev := stopGrace
		stopGrace = 100 * time.Millisecond
		t.Cleanup(func() { stopGrace = prev })
		block := make(chan struct{})
		t.Cleanup(func() { close(block) })
		start := time.Now()
		code, _, timedOut := StartWithin(func() (int, error) {
			<-block
			return TestPass, nil
		}, 50*time.Millisecond, func() {})
		if !timedOut || code != InternalError {
			t.Fatalf("got %d, timedOut %v", code, timedOut)
		}
		if took := time.Since(start); took > time.Second {
			t.Errorf("took %s; the grace period should bound it", took)
		}
	})
	t.Run("the plugin's own late result is not used", func(t *testing.T) {
		code, err, timedOut := StartWithin(func() (int, error) {
			time.Sleep(150 * time.Millisecond)
			return TestPass, nil
		}, 20*time.Millisecond, func() {})
		if !timedOut || code != InternalError || err == nil {
			t.Errorf("got %d, %v, timedOut %v: a pass after the timeout must not count", code, err, timedOut)
		}
	})
}
