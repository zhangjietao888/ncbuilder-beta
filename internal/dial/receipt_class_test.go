package dial

import "testing"

func TestOnlyMissingTickingareaRemovalIsHarmless(t *testing.T) {
	if !isAuxFailCmd("tickingarea remove ncbuild") {
		t.Fatal("removing a not-yet-created named area is the expected no-op")
	}
	if !isAuxFailCmd("kill @e[type=item]") {
		t.Fatal("empty item cleanup is a harmless no-op")
	}
	if isAuxFailCmd("tickingarea add 0 0 0 63 200 63 ncbuild") {
		t.Fatal("failed tickingarea creation must not be hidden as harmless aux failure")
	}
	if isAuxFailCmd("fill 0 0 0 15 19 15 stone") {
		t.Fatal("a rejected building fill must remain a real failure")
	}
}
