package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestBuildFileMetaLayout(t *testing.T) {
	meta := buildFileMeta(uidUSStorage, "1.2.3.4.5", uidExplicitLE)
	if !bytes.Equal(meta[:128], make([]byte, 128)) || string(meta[128:132]) != "DICM" {
		t.Fatal("preamble or magic missing")
	}
	// (0002,0000) UL, length 4
	if !bytes.Equal(meta[132:140], []byte{2, 0, 0, 0, 'U', 'L', 4, 0}) {
		t.Fatalf("group length header %v", meta[132:140])
	}
	groupLength := int(binary.LittleEndian.Uint32(meta[140:144]))
	if groupLength != len(meta)-144 {
		t.Fatalf("group length %d, rest is %d", groupLength, len(meta)-144)
	}
	if !bytes.Contains(meta, []byte{2, 0, 1, 0, 'O', 'B', 0, 0, 2, 0, 0, 0, 0, 1}) {
		t.Fatal("file meta information version is wrong")
	}
	if len(meta)%2 != 0 {
		t.Fatal("meta must have even length")
	}
}

func TestStoreWriterCommitsAtomically(t *testing.T) {
	sp, err := openSpool(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w, err := sp.newStore(uidCTStorage, "1.2.3", uidImplicitLE)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("payload"))
	if files, _ := sp.queued(); len(files) != 0 {
		t.Fatal("file visible in the queue before commit")
	}
	path, err := w.Commit()
	if err != nil {
		t.Fatal(err)
	}
	if files, _ := sp.queued(); len(files) != 1 || files[0] != path {
		t.Fatalf("queue %v", files)
	}
	f := readStoredFile(t, path)
	if string(f.dataset) != "payload" || f.meta[0x0010] != uidImplicitLE {
		t.Fatalf("unexpected file %+v", f)
	}
	select {
	case <-sp.wake:
	default:
		t.Fatal("uploader was not woken")
	}
}

func TestStoreWriterAbortLeavesNothing(t *testing.T) {
	sp, _ := openSpool(t.TempDir())
	w, _ := sp.newStore(uidCTStorage, "1.2.3", uidImplicitLE)
	w.Abort()
	if left, _ := filepath.Glob(filepath.Join(sp.tmpDir, "*")); len(left) != 0 {
		t.Fatalf("tmp files left: %v", left)
	}
}

func TestOpenSpoolRemovesPartialFilesButKeepsQueue(t *testing.T) {
	root := t.TempDir()
	sp, _ := openSpool(root)
	_ = os.WriteFile(filepath.Join(sp.tmpDir, "half.dcm"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(sp.queueDir, "keep.dcm"), []byte("x"), 0o644)
	sp2, _ := openSpool(root)
	if left, _ := filepath.Glob(filepath.Join(sp2.tmpDir, "*")); len(left) != 0 {
		t.Fatal("partial file survived restart")
	}
	if files, _ := sp2.queued(); len(files) != 1 {
		t.Fatalf("queued file lost: %v", files)
	}
}

func TestSanitizeUID(t *testing.T) {
	if sanitizeUID("1.2.3/../x") != "1.2.3.." || sanitizeUID("") != "unknown" {
		t.Fatal("unexpected sanitisation")
	}
}
