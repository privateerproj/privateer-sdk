package interrupt

import (
	"os"
	"sync"
	"testing"
	"time"
)

func TestListen(t *testing.T) {
	var subscribed []chan<- os.Signal
	var mu sync.Mutex
	notify = func(ch chan<- os.Signal) {
		mu.Lock()
		defer mu.Unlock()
		subscribed = append(subscribed, ch)
	}

	if Received() {
		t.Fatal("Received before any interrupt")
	}
	Listen()
	Listen()
	if len(subscribed) != 1 {
		t.Fatalf("Listen subscribed %d times, want once", len(subscribed))
	}
	if Received() {
		t.Fatal("Received before any interrupt")
	}

	subscribed[0] <- os.Interrupt
	deadline := time.Now().Add(5 * time.Second)
	for !Received() {
		if time.Now().After(deadline) {
			t.Fatal("the interrupt was never recorded")
		}
		time.Sleep(time.Millisecond)
	}
}
