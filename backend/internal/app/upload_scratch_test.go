package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// useScratchDir points os.TempDir at dir. Unix reads TMPDIR and Windows reads
// TMP and TEMP, so all three are set and the test runs on either.
func useScratchDir(t *testing.T, dir string) {
	t.Helper()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, dir)
	}
}

// The directory multipart uploads spill into has to exist before the first
// upload: pointing TMPDIR at a volume is not enough, because Go never creates
// it, and a missing directory fails every upload over a megabyte.
func TestPrepareUploadScratchDirCreatesTheDirectory(t *testing.T) {
	scratch := filepath.Join(t.TempDir(), "incoming")
	useScratchDir(t, scratch)

	prepareUploadScratchDir()

	info, err := os.Stat(scratch)
	if err != nil {
		t.Fatalf("scratch directory was not created: %v", err)
	}
	if !info.IsDir() {
		t.Fatal("scratch path is not a directory")
	}
}

// A crash mid-upload leaves the spill file behind, and nothing else ever
// removes it: on a small volume those add up until uploads start failing.
func TestPrepareUploadScratchDirClearsAbandonedSpillFiles(t *testing.T) {
	scratch := t.TempDir()
	useScratchDir(t, scratch)

	abandoned := filepath.Join(scratch, "multipart-1234567890")
	if err := os.WriteFile(abandoned, []byte("left behind by a crash"), 0o600); err != nil {
		t.Fatalf("seed abandoned file: %v", err)
	}
	keep := filepath.Join(scratch, "something-else.txt")
	if err := os.WriteFile(keep, []byte("not ours"), 0o600); err != nil {
		t.Fatalf("seed unrelated file: %v", err)
	}

	prepareUploadScratchDir()

	if _, err := os.Stat(abandoned); !os.IsNotExist(err) {
		t.Fatalf("abandoned spill file survived: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("an unrelated file was removed: %v", err)
	}
}

// os.TempDir falls back to a platform default when TMPDIR is empty, and that
// default must not be wiped: only files the multipart reader names are removed.
func TestPrepareUploadScratchDirLeavesOtherFilesAlone(t *testing.T) {
	scratch := t.TempDir()
	useScratchDir(t, scratch)
	for _, name := range []string{"report.pdf", "multipartish", "x-multipart-999"} {
		if err := os.WriteFile(filepath.Join(scratch, name), []byte("keep"), 0o600); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}

	prepareUploadScratchDir()

	entries, err := os.ReadDir(scratch)
	if err != nil {
		t.Fatalf("read scratch: %v", err)
	}
	if len(entries) != 3 {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("expected all three files to stay, found %d: %s", len(entries), strings.Join(names, ", "))
	}
}
