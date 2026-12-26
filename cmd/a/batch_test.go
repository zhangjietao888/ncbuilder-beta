package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseBatchJobLineWithQuotedPathAndSpeed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "my castle.bdx")
	if err := os.WriteFile(path, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	job, err := parseBatchJobLine(`load "` + path + `" set 100 -60 -200 1234.5`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{path, "100", "-60", "-200", "1234.5"}
	if len(job.Args) != len(want) {
		t.Fatalf("args=%q want=%q", job.Args, want)
	}
	for i := range want {
		if job.Args[i] != want[i] {
			t.Fatalf("arg[%d]=%q want=%q", i, job.Args[i], want[i])
		}
	}
}

func TestParseBatchJobLineRejectsMissingCoordinateOrFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.schem")
	if err := os.WriteFile(path, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := parseBatchJobLine(path); err == nil {
		t.Fatal("missing coords must fail")
	}
	if _, err := parseBatchJobLine(filepath.Join(dir, "missing.bdx") + " 1 2 3"); err == nil {
		t.Fatal("missing file must fail")
	}
	if _, err := parseBatchJobLine(dir + " 1 2 3"); err == nil {
		t.Fatal("directory must fail")
	}
}

func TestBatchQueueSnapshotAndClear(t *testing.T) {
	batchMu.Lock()
	oldQueue, oldRunning, oldTotal, oldDone, oldOK, oldFail := batchQueue, batchRunning, batchTotal, batchDone, batchOK, batchFail
	batchQueue, batchRunning, batchTotal, batchDone, batchOK, batchFail = nil, false, 0, 0, 0, 0
	batchMu.Unlock()
	defer func() {
		batchMu.Lock()
		batchQueue, batchRunning, batchTotal, batchDone, batchOK, batchFail = oldQueue, oldRunning, oldTotal, oldDone, oldOK, oldFail
		batchMu.Unlock()
	}()
	batchEnqueue(batchJob{Label: "one"})
	batchEnqueue(batchJob{Label: "two"})
	if running, total, done, ok, fail, pending := batchSnapshot(); running || total != 2 || done != 0 || ok != 0 || fail != 0 || pending != 2 {
		t.Fatalf("bad snapshot: %v %v %v %v %v %v", running, total, done, ok, fail, pending)
	}
	if n := batchClearPending(); n != 2 {
		t.Fatalf("cleared %d want 2", n)
	}
	if _, total, _, _, _, pending := batchSnapshot(); total != 0 || pending != 0 {
		t.Fatalf("not cleared: total=%d pending=%d", total, pending)
	}
}
