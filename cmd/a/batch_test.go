package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

func TestLoadInlinePrefillOptions(t *testing.T) {
	cases := []struct {
		args    []string
		prefill bool
		exp     bool
		cleanN  int
	}{
		{[]string{"a.schem", "1", "2", "3"}, true, false, 4},
		{[]string{"--no-prefill", "a.schem", "1", "2", "3"}, false, true, 4},
		{[]string{"a.schem", "1", "2", "3", "9000", "--prefill=off"}, false, true, 5},
		{[]string{"--prefill=off", "a.schem", "1", "2", "3"}, false, true, 4},
		{[]string{"a.schem", "1", "2", "3", "--prefill=ON"}, true, true, 4},
	}
	for _, c := range cases {
		clean, opt, err := parseLoadInlineOptions(c.args)
		if err != nil || opt.prefill != c.prefill || opt.prefillExplicit != c.exp || len(clean) != c.cleanN {
			t.Fatalf("args=%q clean=%q opt=%+v err=%v", c.args, clean, opt, err)
		}
	}
	if _, _, err := parseLoadInlineOptions([]string{"a.schem", "--prefill=maybe"}); err == nil {
		t.Fatal("invalid prefill value must fail")
	}
}

func TestBatchJobPreservesNoPrefill(t *testing.T) {
	p := filepath.Join(t.TempDir(), "castle.bdx")
	if err := os.WriteFile(p, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	job, err := parseBatchJobLine(`load "` + p + `" 100 -60 -200 8000 --prefill=off`)
	if err != nil {
		t.Fatal(err)
	}
	if len(job.Args) < 2 || job.Args[len(job.Args)-1] != "--prefill=off" {
		t.Fatalf("batch lost prefill option: %q", job.Args)
	}
	if !strings.Contains(job.Label, "[不预清空]") {
		t.Fatalf("label must show disabled prefill: %q", job.Label)
	}
}

func TestDisconnectIsRetryableButFormatErrorIsPermanent(t *testing.T) {
	for _, msg := range []string{
		"连接已断开（当前没有可用会话），先重连再续导",
		"第 12 片下发中断：连接已断开",
		"导入失败：服务端中断，use of closed network connection",
		"load1 重试次数用完：鉴权 token 已过期",
	} {
		if fatalImportError(fmt.Errorf("%s", msg)) {
			t.Errorf("connection/auth-refresh error must remain on current batch item: %q", msg)
		}
	}
	for _, msg := range []string{
		"解析失败：NBT 解析失败 unknown tag '80'",
		"不支持的格式 .xyz",
		"账号或密码为空",
		"没有登录凭据",
		"文件不存在",
	} {
		if !fatalImportError(fmt.Errorf("%s", msg)) {
			t.Errorf("permanent error should be returned to batch for skip: %q", msg)
		}
	}
}
