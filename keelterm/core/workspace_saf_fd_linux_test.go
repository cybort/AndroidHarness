//go:build linux && (androidbridge || !android)

package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSAFBorrowedDescriptorAndBound(t *testing.T) {
	f, e := os.CreateTemp(t.TempDir(), "record")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	res, e := safDescriptor(context.Background(), int(f.Fd()), "workspace_create", strings.Repeat("x", 65536))
	if e != nil || res != "created 65536 bytes" {
		t.Fatalf("%q %v", res, e)
	}
	if _, e = f.Seek(0, 0); e != nil {
		t.Fatal("broker closed a borrowed descriptor", e)
	}
	res, e = safDescriptor(context.Background(), int(f.Fd()), "workspace_read", "")
	if e != nil || len(res) != 65536 {
		t.Fatalf("exact-limit read: %d bytes, %v", len(res), e)
	}
	if _, e = f.WriteString("x"); e != nil {
		t.Fatal(e)
	}
	if _, e = f.Seek(0, 0); e != nil {
		t.Fatal(e)
	}
	if _, e = safDescriptor(context.Background(), int(f.Fd()), "workspace_read", ""); e == nil {
		t.Fatal("accepted a document larger than 64 KiB")
	}
}

func TestSAFPipeReadAndCancellation(t *testing.T) {
	r, w, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	defer w.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, e := safDescriptor(ctx, int(r.Fd()), "workspace_read", ""); e == nil {
		t.Fatal("pipe read ignored deadline")
	}
	if _, e := w.WriteString("provider pipe"); e != nil {
		t.Fatal(e)
	}
	w.Close()
	got, e := safDescriptor(context.Background(), int(r.Fd()), "workspace_read", "")
	if e != nil || got != "provider pipe" {
		t.Fatalf("%q %v", got, e)
	}
}
