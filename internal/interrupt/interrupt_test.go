package interrupt

import (
	"os"
	"sync"
	"testing"
	"time"
)

// reset puts the package back as it is when a process starts: not listening,
// nothing received, and the real subscription. Listen runs once per process
// and Received stays true once set, so a test that does not reset them fails
// when it runs a second time, as `go test -count=2` or -shuffle does.
func reset(t *testing.T) {
	t.Helper()
	restore := notify
	received.Store(false)
	listen = sync.Once{}
	t.Cleanup(func() {
		notify = restore
		received.Store(false)
		listen = sync.Once{}
	})
}

// subscriptions replaces notify with one that records the channels Listen
// subscribes, instead of signalling the test's own process.
func subscriptions(t *testing.T) func() []chan<- os.Signal {
	t.Helper()
	var mu sync.Mutex
	var subscribed []chan<- os.Signal
	notify = func(ch chan<- os.Signal) {
		mu.Lock()
		defer mu.Unlock()
		subscribed = append(subscribed, ch)
	}
	return func() []chan<- os.Signal {
		mu.Lock()
		defer mu.Unlock()
		return append([]chan<- os.Signal(nil), subscribed...)
	}
}

func waitReceived(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !Received() {
		if time.Now().After(deadline) {
			t.Fatal("the interrupt was never recorded")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestListen(t *testing.T) {
	reset(t)
	subscribed := subscriptions(t)

	if Received() {
		t.Fatal("Received before any interrupt")
	}
	Listen()
	Listen()
	if got := len(subscribed()); got != 1 {
		t.Fatalf("Listen subscribed %d times, want once", got)
	}
	if Received() {
		t.Fatal("Received before any interrupt")
	}

	subscribed()[0] <- os.Interrupt
	waitReceived(t)
}

// An interrupt that arrives while nothing listens is not recorded: Received
// says whether one arrived after Listen.
func TestReceived_FalseUntilListenAndAnInterrupt(t *testing.T) {
	reset(t)
	subscribed := subscriptions(t)

	if Received() {
		t.Fatal("Received before Listen")
	}
	if got := len(subscribed()); got != 0 {
		t.Fatalf("%d subscriptions before Listen, want none", got)
	}
	Listen()
	time.Sleep(20 * time.Millisecond)
	if Received() {
		t.Error("Received after Listen with no interrupt")
	}
}

// Once recorded, an interrupt stays recorded, however many follow it, and the
// subscription is not dropped.
func TestReceived_StaysTrue(t *testing.T) {
	reset(t)
	subscribed := subscriptions(t)
	Listen()

	ch := subscribed()[0]
	ch <- os.Interrupt
	waitReceived(t)
	ch <- os.Interrupt
	time.Sleep(20 * time.Millisecond)
	if !Received() {
		t.Error("Received went back to false after a second interrupt")
	}
}

// The package must give the same answers when its tests run again in one
// process, which is what -count and -shuffle do.
func TestListen_RunsAgainInOneProcess(t *testing.T) {
	for i := 0; i < 3; i++ {
		reset(t)
		subscribed := subscriptions(t)
		if Received() {
			t.Fatalf("round %d: Received before any interrupt", i)
		}
		Listen()
		if got := len(subscribed()); got != 1 {
			t.Fatalf("round %d: Listen subscribed %d times, want once", i, got)
		}
		subscribed()[0] <- os.Interrupt
		waitReceived(t)
	}
}
