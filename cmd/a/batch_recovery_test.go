package main

import (
	"encoding/json"
	"os"
	"testing"
)

func TestBatchRecoveryStatePersistsOnlyRunningBatchAndSilentCause(t *testing.T) {
	t.Setenv("AppData", t.TempDir())
	batchMu.Lock()
	oldQueue, oldRunning, oldTotal, oldDone, oldOK, oldFail := batchQueue, batchRunning, batchTotal, batchDone, batchOK, batchFail
	oldCurrent, oldServer, oldSilent := batchCurrent, batchServer, batchSilentDrop
	batchQueue, batchRunning, batchTotal, batchDone, batchOK, batchFail = nil, false, 0, 0, 0, 0
	batchCurrent, batchServer, batchSilentDrop = nil, "", false
	batchMu.Unlock()
	defer func() {
		batchMu.Lock()
		batchQueue, batchRunning, batchTotal, batchDone, batchOK, batchFail = oldQueue, oldRunning, oldTotal, oldDone, oldOK, oldFail
		batchCurrent, batchServer, batchSilentDrop = oldCurrent, oldServer, oldSilent
		batchMu.Unlock()
		clearBatchDiskState()
	}()

	// 空闲、单栋或对话框阶段：不落盘。
	saveBatchStateLocked()
	if _, err := os.Stat(batchStateFile()); !os.IsNotExist(err) {
		t.Fatalf("inactive batch must not create recovery state: %v", err)
	}
	cur := batchJob{Args: []string{"cur.bdx", "1", "-60", "2"}, Label: "cur"}
	next := batchJob{Args: []string{"next.schem", "3", "-60", "4"}, Label: "next"}
	batchMu.Lock()
	batchRunning, batchTotal, batchDone, batchOK, batchFail = true, 3, 1, 1, 0
	batchCurrent, batchServer, batchSilentDrop = &cur, "38181526", true
	batchQueue = []batchJob{next}
	saveBatchStateLocked()
	batchMu.Unlock()
	raw, err := os.ReadFile(batchStateFile())
	if err != nil {
		t.Fatal(err)
	}
	var st persistedBatchState
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	if !st.InterruptedBySilent || st.Server != "38181526" || st.Total != 3 || st.Done != 1 || st.Current == nil || st.Current.Label != "cur" || len(st.Queue) != 1 || st.Queue[0].Label != "next" {
		t.Fatalf("bad recovery state: %+v", st)
	}
	if !hasPendingSilentBatchRecovery() {
		t.Fatal("startup detector must recognize persisted silent-interrupted active batch")
	}

	// 看门狗标记必须同时要求批次运行且导入真正在执行。
	impMu.Lock()
	oldActive := impActive
	impActive = false
	impMu.Unlock()
	if markBatchSilentDisconnect() {
		t.Fatal("idle connection must not mark silent batch interruption")
	}
	impMu.Lock()
	impActive = true
	impMu.Unlock()
	batchSilentDrop = false
	if !markBatchSilentDisconnect() {
		t.Fatal("active batch must record silent interruption")
	}
	if !hasPendingSilentBatchRecovery() {
		t.Fatal("silent interruption marker must produce a pending recovery")
	}
	impMu.Lock()
	impActive = oldActive
	impMu.Unlock()
	clearBatchDiskState()
	if _, err := os.Stat(batchStateFile()); !os.IsNotExist(err) {
		t.Fatalf("clear must remove recovery state: %v", err)
	}
}
