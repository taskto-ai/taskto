package knowledge

import (
	"slices"
	"testing"
)

func TestLargeFilesKeepOnlyTheCurrentBytesThroughHistoryRewrites(t *testing.T) {
	tick(t)
	s, dataDir := newStore(t, Options{})
	sp := writable(1)
	first, second, other := []byte("first take of the song"), []byte("second take of the song"), []byte("a voice memo")
	r := must[Result](t)(s.Put(ctx, sp, "song.mp3", first, "", alice, ""))
	must[Result](t)(s.Put(ctx, sp, "memo.mp3", other, "", alice, ""))
	r = must[Result](t)(s.Put(ctx, sp, "song.mp3", second, r.Doc.Version, alice, ""))
	if got, want := objectsOnDisk(t, dataDir, sp), sortedOIDs(second, other); !slices.Equal(got, want) {
		t.Fatalf("objects after the replacement = %v, want %v", got, want)
	}

	must[Removed](t)(s.RemoveOldVersions(ctx, sp, "song.mp3", r.Doc.Version, bob))
	if got, want := objectsOnDisk(t, dataDir, sp), sortedOIDs(second, other); !slices.Equal(got, want) {
		t.Fatalf("objects after removing old versions = %v, want %v", got, want)
	}

	if _, err := s.AnonymizeAuthors(ctx, sp, []string{alice.Email}); err != nil {
		t.Fatal(err)
	}
	if got, want := objectsOnDisk(t, dataDir, sp), sortedOIDs(second, other); !slices.Equal(got, want) {
		t.Fatalf("objects after anonymizing = %v, want %v", got, want)
	}

	must[Result](t)(s.Delete(ctx, sp, "memo.mp3", "", bob, ""))
	must[Removed](t)(s.RemoveOldVersions(ctx, sp, "memo.mp3", "", bob))
	if got, want := objectsOnDisk(t, dataDir, sp), sortedOIDs(second); !slices.Equal(got, want) {
		t.Fatalf("objects after deleting a large file and removing its history = %v, want %v", got, want)
	}
}
