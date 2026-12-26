package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDevLogWritesImportAndExportErrors(t *testing.T) {
	devLogClose()
	p := filepath.Join(t.TempDir(), "logs", "nc-dev.log")
	if err := initDevLog(false, "", p); err != nil {
		t.Fatal(err)
	}
	devLogf("IMPORT", "ERROR task=%q err=%v", "a.schem", "disconnect")
	devLogf("EXPORT", "ERROR task=%q err=%v", "b", "timeout")
	devLogf("BATCH", "ERROR_SKIP index=1/2 job=%q err=%v", "c", "fail")
	devLogClose()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, want := range []string{"[IMPORT] ERROR", "a.schem", "[EXPORT] ERROR", "timeout", "[BATCH] ERROR_SKIP", "index=1/2"} {
		if !strings.Contains(s, want) {
			t.Fatalf("log missing %q:\n%s", want, s)
		}
	}
}

func TestDevLogDisabledByDefault(t *testing.T) {
	devLogClose()
	if err := initDevLog(false, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := devLogFileForTest(); got != "" {
		t.Fatalf("default logger should be disabled, got %q", got)
	}
	devLogf("IMPORT", "ERROR should not exist")
}
