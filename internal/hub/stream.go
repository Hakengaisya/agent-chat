package hub

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync/atomic"

	"github.com/agent-chat/agent-chat/internal/domain"
)

const (
	defaultEventRingCap   = 1024
	defaultEventSubBuffer = 256
)

// EventSubscription represents an active WebSocket stream subscriber with explicit
// overflow tracking so slow consumers trigger resync instead of silent event loss.
type EventSubscription struct {
	id             uint64
	ch             chan domain.WSEvent
	overflowed     atomic.Bool
	overflowNotify chan struct{}
	broker         *EventBroker
}

// Events returns the buffered live event channel for this subscription.
func (s *EventSubscription) Events() <-chan domain.WSEvent {
	return s.ch
}

// OverflowNotify signals when this subscription exceeded its buffer capacity and missed events.
func (s *EventSubscription) OverflowNotify() <-chan struct{} {
	return s.overflowNotify
}

// TakeOverflow atomically checks and clears the overflow marker.
func (s *EventSubscription) TakeOverflow() bool {
	return s.overflowed.Swap(false)
}

// Close detaches the subscription from its broker.
func (s *EventSubscription) Close() {
	if s == nil || s.broker == nil {
		return
	}
	s.broker.UnsubscribeStream(s.id)
}

// EventStreamResume describes an atomic subscription + replay/snapshot anchor at connect time.
type EventStreamResume struct {
	BootID       string
	CurrentSeq   uint64
	Resumed      bool
	Replay       []domain.WSEvent
	Subscription *EventSubscription
}

func newBootID() string {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("boot_%d", defaultEventRingCap)
	}
	return "boot_" + hex.EncodeToString(raw[:])
}

// BootID returns the unique identifier for this server broker lifetime.
func (b *EventBroker) BootID() string {
	return b.bootID
}

// SubscribeEventsFrom atomically attaches a new stream subscription at the current broker sequence
// and returns any missed events if clientBootID and afterSeq fall within the replay ring.
func (b *EventBroker) SubscribeEventsFrom(clientBootID string, afterSeq uint64) EventStreamResume {
	sub := &EventSubscription{
		id:             b.nextID.Add(1),
		ch:             make(chan domain.WSEvent, defaultEventSubBuffer),
		overflowNotify: make(chan struct{}, 1),
		broker:         b,
	}

	b.streamMu.Lock()
	currentSeq := b.nextEventSeq
	var replay []domain.WSEvent
	resumed := false

	if clientBootID != "" && clientBootID == b.bootID {
		if afterSeq == currentSeq {
			resumed = true
		} else if afterSeq < currentSeq && b.ringCount > 0 {
			oldestIdx := (b.ringHead - b.ringCount + len(b.ring)) % len(b.ring)
			oldestSeq := b.ring[oldestIdx].Seq
			if afterSeq+1 >= oldestSeq {
				resumed = true
				for i := 0; i < b.ringCount; i++ {
					ev := b.ring[(oldestIdx+i)%len(b.ring)]
					if ev.Seq > afterSeq {
						replay = append(replay, ev)
					}
				}
			}
		}
	}

	b.streams[sub.id] = sub
	b.streamMu.Unlock()

	return EventStreamResume{
		BootID:       b.bootID,
		CurrentSeq:   currentSeq,
		Resumed:      resumed,
		Replay:       replay,
		Subscription: sub,
	}
}

// UnsubscribeStream removes a stream subscription by ID.
func (b *EventBroker) UnsubscribeStream(id uint64) {
	b.streamMu.Lock()
	delete(b.streams, id)
	b.streamMu.Unlock()
}

func isReplayBarrierEvent(evType string) bool {
	switch evType {
	case "room.deleted", "message.updated", "member.removed":
		return true
	default:
		return false
	}
}

func (b *EventBroker) publishToStream(ev domain.WSEvent) domain.WSEvent {
	b.streamMu.Lock()
	b.nextEventSeq++
	ev.Seq = b.nextEventSeq

	if isReplayBarrierEvent(ev.Type) {
		clear(b.ring)
		b.ringHead = 0
		b.ringCount = 0
	} else if len(b.ring) > 0 {
		b.ring[b.ringHead] = ev
		b.ringHead = (b.ringHead + 1) % len(b.ring)
		if b.ringCount < len(b.ring) {
			b.ringCount++
		}
	}

	for _, sub := range b.streams {
		select {
		case sub.ch <- ev:
		default:
			sub.overflowed.Store(true)
			select {
			case sub.overflowNotify <- struct{}{}:
			default:
			}
		}
	}
	b.streamMu.Unlock()
	return ev
}
