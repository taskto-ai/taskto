package live

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	benchEvents    = 200
	benchPayload   = 100
	benchSlowAfter = 64
)

var benchLeaves atomic.Int64

var benchTopic = Topic{Kind: "bench", SpaceID: 1, Generation: 1, ResourceID: 1}

func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(p * float64(len(sorted)) / 100))
	return sorted[min(max(rank, 1), len(sorted))-1]
}

type listener struct {
	events <-chan Event
	stop   func()
	got    []time.Duration
	last   int64
	resync bool
}

func subscribeAll(b *testing.B, h *Hub, n int, firstUser int64) []*listener {
	b.Helper()
	out := make([]*listener, n)
	for i := range out {
		events, _, stop, err := h.Subscribe(b.Context(), benchTopic, firstUser+int64(i))
		if err != nil {
			b.Fatal(err)
		}
		out[i] = &listener{events: events, stop: stop}
	}
	return out
}

func (l *listener) drain(want int, delivered chan<- struct{}) {
	l.got = make([]time.Duration, 0, want)
	for ev := range l.events {
		switch ev.Type {
		case TypeResync:
			l.resync = true
		case TypeReady:
		default:
			sent, err := strconv.ParseInt(string(ev.Data), 10, 64)
			if err != nil {
				continue
			}
			l.got = append(l.got, time.Duration(time.Now().UnixNano()-sent))
			l.last = ev.Seq
			delivered <- struct{}{}
		}
	}
}

func publishStamped(b *testing.B, h *Hub) {
	b.Helper()
	data := strconv.AppendInt(make([]byte, 0, 20), time.Now().UnixNano(), 10)
	if _, err := h.Publish(benchTopic, "bench", data); err != nil {
		b.Fatal(err)
	}
}

func awaitDelivered(b *testing.B, delivered <-chan struct{}, want int) {
	b.Helper()
	timeout := time.After(time.Minute)
	for got := range want {
		select {
		case <-delivered:
		case <-timeout:
			b.Fatalf("%d of %d events were delivered after a minute", got, want)
		}
	}
}

func BenchmarkFanOut(b *testing.B) {
	for _, subs := range []int{1, 100, 1000} {
		b.Run(fmt.Sprintf("subscribers=%d", subs), func(b *testing.B) {
			h := New(Config{Buffer: benchEvents + 2})
			b.Cleanup(h.EndStreams)
			var lat []time.Duration
			var deliveries int64
			for b.Loop() {
				b.StopTimer()
				listeners := subscribeAll(b, h, subs, 1)
				delivered := make(chan struct{}, subs*benchEvents)
				var wg sync.WaitGroup
				for _, l := range listeners {
					wg.Go(func() { l.drain(benchEvents, delivered) })
				}
				b.StartTimer()
				for range benchEvents {
					publishStamped(b, h)
				}
				awaitDelivered(b, delivered, subs*benchEvents)
				b.StopTimer()
				for _, l := range listeners {
					l.stop()
				}
				wg.Wait()
				for _, l := range listeners {
					lat = append(lat, l.got...)
					deliveries += int64(len(l.got))
				}
				b.StartTimer()
			}
			slices.Sort(lat)
			b.ReportMetric(float64(deliveries)/b.Elapsed().Seconds(), "events/s")
			b.ReportMetric(float64(benchEvents*b.N)/b.Elapsed().Seconds(), "published/s")
			b.ReportMetric(float64(percentile(lat, 50).Microseconds())/1000, "p50-ms")
			b.ReportMetric(float64(percentile(lat, 99).Microseconds())/1000, "p99-ms")
			benchLeaves.Add(1)
		})
	}
}

func BenchmarkSlowSubscriber(b *testing.B) {
	const healthy, events = 100, benchSlowAfter * 4
	h := New(Config{Buffer: benchSlowAfter})
	b.Cleanup(h.EndStreams)
	var lat []time.Duration
	var deliveries int64
	for b.Loop() {
		b.StopTimer()
		slow, _, stopSlow, err := h.Subscribe(b.Context(), benchTopic, 1)
		if err != nil {
			b.Fatal(err)
		}
		listeners := subscribeAll(b, h, healthy, 2)
		delivered := make(chan struct{}, healthy*events)
		var wg sync.WaitGroup
		for _, l := range listeners {
			wg.Go(func() { l.drain(events, delivered) })
		}
		b.StartTimer()
		for range events {
			publishStamped(b, h)
			awaitDelivered(b, delivered, healthy)
		}
		b.StopTimer()
		if !endedWithResync(slow) {
			b.Fatal("the subscriber that never read was not dropped with a resync")
		}
		stopSlow()
		for _, l := range listeners {
			l.stop()
		}
		wg.Wait()
		for _, l := range listeners {
			if l.resync || len(l.got) != events {
				b.Fatalf("a reading subscriber got %d of %d events, resync %v", len(l.got), events, l.resync)
			}
			lat = append(lat, l.got...)
			deliveries += int64(len(l.got))
		}
		b.StartTimer()
	}
	slices.Sort(lat)
	b.ReportMetric(float64(deliveries)/b.Elapsed().Seconds(), "events/s")
	b.ReportMetric(float64(percentile(lat, 99).Microseconds())/1000, "p99-ms")
	benchLeaves.Add(1)
}

func endedWithResync(events <-chan Event) bool {
	var resync bool
	timeout := time.After(10 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return resync
			}
			resync = resync || ev.Type == TypeResync
		case <-timeout:
			return false
		}
	}
}

func heapInUse() float64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return float64(m.HeapAlloc)
}

func BenchmarkSubscriberMemory(b *testing.B) {
	const subs = 1000
	var idle, full, dropped float64
	for b.Loop() {
		b.StopTimer()
		h := New(Config{Buffer: benchSlowAfter, MaxStreams: 1})
		base := heapInUse()
		held := make([]<-chan Event, subs)
		stops := make([]func(), subs)
		for i := range subs {
			events, _, stop, err := h.Subscribe(context.Background(), benchTopic, int64(i+1))
			if err != nil {
				b.Fatal(err)
			}
			held[i], stops[i] = events, stop
		}
		idle += (heapInUse() - base) / subs
		payload, err := json.Marshal(string(make([]byte, benchPayload)))
		if err != nil {
			b.Fatal(err)
		}
		for range benchSlowAfter - 1 {
			if _, err := h.Publish(benchTopic, "bench", payload); err != nil {
				b.Fatal(err)
			}
		}
		full += (heapInUse() - base) / subs
		b.StartTimer()
		if _, err := h.Publish(benchTopic, "bench", payload); err != nil {
			b.Fatal(err)
		}
		b.StopTimer()
		dropped += (heapInUse() - base) / subs
		for _, events := range held {
			if !endedWithResync(events) {
				b.Fatal("a subscriber whose queue overflowed got no resync")
			}
		}
		for _, stop := range stops {
			stop()
		}
		h.EndStreams()
		b.StartTimer()
	}
	b.ReportMetric(idle/float64(b.N), "B/idle-subscriber")
	b.ReportMetric(full/float64(b.N), "B/full-queue-subscriber")
	b.ReportMetric(dropped/float64(b.N), "B/dropped-subscriber")
	benchLeaves.Add(1)
}
