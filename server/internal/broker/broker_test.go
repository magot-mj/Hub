package broker

import (
	"sync"
	"testing"
	"time"
)

func TestFanOutAndUnsubscribe(t *testing.T) {
	b := New()
	ch1, unsub1 := b.Subscribe(4)
	ch2, unsub2 := b.Subscribe(4)
	defer unsub2()

	b.Publish(Event{Type: "state", Data: "v1"})

	for i, ch := range []<-chan Event{ch1, ch2} {
		select {
		case ev := <-ch:
			if ev.Type != "state" || ev.Data != "v1" {
				t.Fatalf("sub %d got %+v", i, ev)
			}
		case <-time.After(time.Second):
			t.Fatalf("sub %d timed out", i)
		}
	}

	unsub1()
	unsub1() // idempotent

	if _, ok := <-ch1; ok {
		t.Fatalf("expected ch1 to be closed after unsubscribe")
	}

	b.Publish(Event{Type: "module_status", Data: "v2"})
	select {
	case ev := <-ch2:
		if ev.Data != "v2" {
			t.Fatalf("sub 2 got %+v, want v2", ev)
		}
	case <-time.After(time.Second):
		t.Fatalf("sub 2 timed out")
	}
}

func TestSlowSubscriberNeverBlocks(t *testing.T) {
	b := New()
	_, unsub := b.Subscribe(1)
	defer unsub()

	done := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func(n int) {
				defer wg.Done()
				for j := 0; j < 25; j++ {
					b.Publish(Event{Type: "state", Data: n*100 + j})
				}
			}(i)
		}
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("Publish blocked on full subscriber")
	}
}
