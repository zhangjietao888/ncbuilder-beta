package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAlgoLabelUsesStandardImportName(t *testing.T) {
	for _, algo := range []string{"", "load", "load1", "unknown-legacy"} {
		got := algoLabel(algo)
		if got != "标准导入" {
			t.Errorf("algoLabel(%q)=%q, want 标准导入", algo, got)
		}
		for _, stale := range []string{"load1", "旧算法", "新算法"} {
			if strings.Contains(got, stale) {
				t.Errorf("user-facing label still exposes %q: %q", stale, got)
			}
		}
	}
}

func TestBatchRejectsRemovedLoad1Alias(t *testing.T) {
	if _, err := parseBatchJobLine(`load1 "some-file.schematic" 1 -60 2`); err == nil {
		t.Fatal("removed load1 alias must not be accepted in batch dialog")
	}
}

func TestBatchContextPersistsInCheckpoint(t *testing.T) {
	cp := importCheckpoint{File: `C:\b\castle.bdx`, InBatch: true, BatchTotal: 2629, BatchDone: 6, BatchOK: 5, BatchFailed: 1, BatchPending: 2622}
	raw, err := json.Marshal(cp)
	if err != nil {
		t.Fatal(err)
	}
	var got importCheckpoint
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if !got.InBatch || got.BatchTotal != 2629 || got.BatchDone != 6 || got.BatchOK != 5 || got.BatchFailed != 1 || got.BatchPending != 2622 {
		t.Fatalf("batch context lost: %+v", got)
	}
	// 旧断点没有字段：零值必须保持“非批量”，不能误报成批量任务。
	var legacy importCheckpoint
	if err := json.Unmarshal([]byte(`{"file":"old.schematic","algo":"load1","tile":2,"tiles":3}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.InBatch || legacy.BatchTotal != 0 {
		t.Fatalf("legacy checkpoint misclassified as batch: %+v", legacy)
	}
}
