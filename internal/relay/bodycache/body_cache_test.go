package bodycache

import (
	"bytes"
	"errors"
	"io"
	"os"
	"testing"
)

type errAfterBytesReader struct {
	data []byte
	pos  int
	err  error
}

func (r *errAfterBytesReader) Read(p []byte) (int, error) {
	if r.pos < len(r.data) {
		n := copy(p, r.data[r.pos:])
		r.pos += n
		return n, nil
	}
	return 0, r.err
}

func (r *errAfterBytesReader) Close() error { return nil }

func TestBodyCacheCleansSpillTempFileOnLimitAndReadError(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(envTmpDir, tmpDir)
	t.Setenv(envMemoryThresholdMB, "1")
	t.Setenv(envBodyMaxMB, "2")

	// 1. Oversized body (> 2 MiB) spills to disk (> 1 MiB) and must remove the temp file on error.
	oversized := bytes.Repeat([]byte("a"), 2*1024*1024+128)
	_, err := New(io.NopCloser(bytes.NewReader(oversized)))
	var tooLarge *BodyTooLargeError
	if !errors.As(err, &tooLarge) {
		t.Fatalf("expected BodyTooLargeError, got %v", err)
	}
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected no leaked spill temp files after oversize error, found %d", len(entries))
	}

	// 2. Read error after spilling to disk must also remove the temp file.
	spilled := bytes.Repeat([]byte("b"), 1*1024*1024+64)
	_, err = New(&errAfterBytesReader{data: spilled, err: errors.New("broken stream")})
	if err == nil {
		t.Fatalf("expected read error")
	}
	entries, err = os.ReadDir(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected no leaked spill temp files after read error, found %d", len(entries))
	}
}
