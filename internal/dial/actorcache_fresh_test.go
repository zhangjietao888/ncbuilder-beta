package dial

import (
	"bytes"
	"testing"

	"nc/internal/mcworld"
)

func TestActorCacheUpsertKeepsLatestSnapshotPerPosition(t *testing.T) {
	actorMu.Lock()
	oldCache, oldLoaded := actorCache, actorLoaded
	actorCache, actorLoaded = nil, true
	upsertActorLocked(mcworld.BlockEntity{X: 1, Y: 2, Z: 3, Raw: []byte("old")})
	upsertActorLocked(mcworld.BlockEntity{X: 4, Y: 5, Z: 6, Raw: []byte("other")})
	upsertActorLocked(mcworld.BlockEntity{X: 1, Y: 2, Z: 3, Raw: []byte("new")})
	actorMu.Unlock()
	defer func() {
		actorMu.Lock()
		actorCache, actorLoaded = oldCache, oldLoaded
		actorMu.Unlock()
	}()
	raw, ok := ActorCacheAt(1, 2, 3)
	if !ok || !bytes.Equal(raw, []byte("new")) {
		t.Fatalf("latest snapshot not returned: ok=%v raw=%q", ok, raw)
	}
	raw[0] = 'X'
	again, _ := ActorCacheAt(1, 2, 3)
	if string(again) != "new" {
		t.Fatalf("caller mutated cache: %q", again)
	}
	if _, ok := ActorCacheAt(9, 9, 9); ok {
		t.Fatal("unexpected snapshot at absent position")
	}
}
