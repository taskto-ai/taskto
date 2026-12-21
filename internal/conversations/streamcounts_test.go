package conversations

import "testing"

func TestStreamCountsAreTheOpenStreamsAndTheBusiestPersonAgainstTheCap(t *testing.T) {
	s := New(nil, nil)
	if c := s.StreamCounts(); c != (StreamCounts{MaxPerPerson: 16}) {
		t.Fatalf("idle: %+v", c)
	}
	var closers []func()
	open := func(user int64) {
		t.Helper()
		closeStream, ok := s.openStream(user)
		if !ok {
			t.Fatalf("user %d's stream was refused", user)
		}
		closers = append(closers, closeStream)
	}
	open(1)
	open(1)
	open(1)
	open(2)
	if c := s.StreamCounts(); c.Open != 4 || c.BusiestPerson != 3 || c.MaxPerPerson != 16 {
		t.Fatalf("busy: %+v", c)
	}
	for _, closeStream := range closers[:3] {
		closeStream()
	}
	if c := s.StreamCounts(); c.Open != 1 || c.BusiestPerson != 1 {
		t.Fatalf("after closing user 1's: %+v", c)
	}
	closers[3]()
	if c := s.StreamCounts(); c.Open != 0 || c.BusiestPerson != 0 {
		t.Fatalf("closed: %+v", c)
	}
}

func TestStreamCountsFollowTheCapThatRefuses(t *testing.T) {
	s := New(nil, nil)
	s.maxStreams = 2
	for range 2 {
		if _, ok := s.openStream(1); !ok {
			t.Fatal("refused under the cap")
		}
	}
	if _, ok := s.openStream(1); ok {
		t.Fatal("a stream over the cap was opened")
	}
	if c := s.StreamCounts(); c.Open != 2 || c.BusiestPerson != 2 || c.MaxPerPerson != 2 {
		t.Fatalf("%+v", c)
	}
}
