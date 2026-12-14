package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/agent-chat/agent-chat/internal/domain"
)

func TestBrokerStreamSeqAndBootID(t *testing.T) {
	b := NewEventBroker()
	if !strings.HasPrefix(b.BootID(), "boot_") || len(b.BootID()) <= len("boot_") {
		t.Fatalf("unexpected boot ID: %q", b.BootID())
	}

	subInit := b.SubscribeEventsFrom("", 0)
	if subInit.Resumed || subInit.CurrentSeq != 0 {
		t.Fatalf("expected initial non-resumed snapshot anchor at seq 0, got %+v", subInit)
	}
	subInit.Subscription.Close()

	for i := 1; i <= 5; i++ {
		b.Broadcast(domain.WSEvent{
			Type:     "message.created",
			RoomSlug: "general",
			TS:       time.Now().UTC(),
			Payload:  map[string]any{"seq": i},
		})
	}

	res := b.SubscribeEventsFrom(b.BootID(), 0)
	defer res.Subscription.Close()
	if !res.Resumed {
		t.Fatalf("expected resumed=true for matching bootID after seq 0")
	}
	if res.CurrentSeq != 5 {
		t.Fatalf("expected CurrentSeq=5, got %d", res.CurrentSeq)
	}
	if len(res.Replay) != 5 {
		t.Fatalf("expected 5 replayed events, got %d", len(res.Replay))
	}
	for i, ev := range res.Replay {
		if ev.Seq != uint64(i+1) {
			t.Fatalf("replay[%d].Seq = %d, want %d", i, ev.Seq, i+1)
		}
	}
}

func TestBrokerSubscribeEventsFromResumeReplayAndEviction(t *testing.T) {
	b := NewEventBroker()
	bootID := b.BootID()

	// Empty broker exact cursor match resumes cleanly with zero replay.
	exact0 := b.SubscribeEventsFrom(bootID, 0)
	exact0.Subscription.Close()
	if !exact0.Resumed || len(exact0.Replay) != 0 {
		t.Fatalf("expected empty exact match to resume with 0 events, got %+v", exact0)
	}

	for i := 0; i < 3; i++ {
		b.Broadcast(domain.WSEvent{
			Type:     "message.created",
			RoomSlug: "general",
			TS:       time.Now().UTC(),
			Payload:  map[string]any{"idx": i + 1},
		})
	}

	partial := b.SubscribeEventsFrom(bootID, 2)
	partial.Subscription.Close()
	if !partial.Resumed || len(partial.Replay) != 1 || partial.Replay[0].Seq != 3 {
		t.Fatalf("expected replay of seq 3 only, got resumed=%v replay=%+v", partial.Resumed, partial.Replay)
	}

	exact3 := b.SubscribeEventsFrom(bootID, 3)
	exact3.Subscription.Close()
	if !exact3.Resumed || len(exact3.Replay) != 0 {
		t.Fatalf("expected exact cursor 3 to resume with 0 events, got %+v", exact3)
	}

	wrongBoot := b.SubscribeEventsFrom("boot_wrong", 2)
	wrongBoot.Subscription.Close()
	if wrongBoot.Resumed {
		t.Fatalf("expected Resumed=false for mismatched bootID")
	}

	futureSeq := b.SubscribeEventsFrom(bootID, 999)
	futureSeq.Subscription.Close()
	if futureSeq.Resumed {
		t.Fatalf("expected Resumed=false for afterSeq > CurrentSeq")
	}

	// Push past ring capacity so early events are evicted.
	for i := 0; i < defaultEventRingCap+20; i++ {
		b.Broadcast(domain.WSEvent{
			Type:     "member.updated",
			RoomSlug: "general",
			TS:       time.Now().UTC(),
			Payload:  map[string]any{"idx": i},
		})
	}

	evicted := b.SubscribeEventsFrom(bootID, 2)
	evicted.Subscription.Close()
	if evicted.Resumed {
		t.Fatalf("expected Resumed=false after ring eviction of seq 2 (CurrentSeq=%d)", evicted.CurrentSeq)
	}

	recent := b.SubscribeEventsFrom(bootID, evicted.CurrentSeq-10)
	recent.Subscription.Close()
	if !recent.Resumed || len(recent.Replay) != 10 {
		t.Fatalf("expected Resumed=true with 10 recent events, got resumed=%v len=%d", recent.Resumed, len(recent.Replay))
	}
}

func TestBrokerStreamOverflowSignalsInsteadOfSilentDrop(t *testing.T) {
	b := NewEventBroker()
	res := b.SubscribeEventsFrom("", 0)
	sub := res.Subscription
	defer sub.Close()

	for i := 0; i < defaultEventSubBuffer+16; i++ {
		b.Broadcast(domain.WSEvent{
			Type:     "member.typing",
			RoomSlug: "general",
			TS:       time.Now().UTC(),
			Payload:  map[string]any{"i": i},
		})
	}

	select {
	case <-sub.OverflowNotify():
	case <-time.After(time.Second):
		t.Fatalf("expected OverflowNotify signal on full subscription buffer")
	}

	if !sub.TakeOverflow() {
		t.Fatalf("expected TakeOverflow()=true after overflowing subscriber buffer")
	}
	if sub.TakeOverflow() {
		t.Fatalf("expected TakeOverflow()=false on second check")
	}
}
