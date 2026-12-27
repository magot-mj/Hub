package broker

import "sync"

type Event struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

type Broker interface {
	Subscribe(bufSize int) (<-chan Event, func())
	Publish(ev Event)
}

type HubBroker struct {
	mu   sync.RWMutex
	subs map[chan Event]struct{}
}

func New() *HubBroker {
	return &HubBroker{
		subs: make(map[chan Event]struct{}),
	}
}

func (b *HubBroker) Subscribe(bufSize int) (<-chan Event, func()) {
	if bufSize <= 0 {
		bufSize = 32
	}
	ch := make(chan Event, bufSize)

	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			b.mu.Lock()
			if _, ok := b.subs[ch]; ok {
				delete(b.subs, ch)
				close(ch)
			}
			b.mu.Unlock()
		})
	}
	return ch, unsub
}

func (b *HubBroker) Publish(ev Event) {
	b.mu.RLock()
	for ch := range b.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	b.mu.RUnlock()
}
