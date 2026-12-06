package zipengine

import (
	"context"
	"errors"
	zip "go.foxforensics.eu/go-zip/zip"
	"os"
	"path/filepath"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	src := filepath.Join(tmp, "input")
	if err := os.MkdirAll(filepath.Join(src, "пустая"), 0700); err != nil {
		t.Fatal(err)
	}
	data := []byte("строка\x00\xff\n")
	if err := os.WriteFile(filepath.Join(src, "пример.txt"), data, 0600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(tmp, "test.zip")
	if err := Create(ctx, src, file); err != nil {
		t.Fatal(err)
	}
	es, err := List(ctx, file)
	if err != nil || len(es) != 2 {
		t.Fatalf("list: %v %v", es, err)
	}
	if err := Test(ctx, file); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(tmp, "output")
	if err := Extract(ctx, file, dst); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "пример.txt")); err != nil || string(got) != string(data) {
		t.Fatalf("read: %q %v", got, err)
	}
	if d, err := os.Stat(filepath.Join(dst, "пустая")); err != nil || !d.IsDir() {
		t.Fatalf("missing empty directory: %v", err)
	}
	if err := Extract(ctx, file, dst); err == nil {
		t.Fatal("overwrote existing destination")
	}
	if err := Create(ctx, src, file); err == nil {
		t.Fatal("overwrote existing ZIP")
	}
	if err := Create(ctx, src, filepath.Join(src, "output.zip")); err == nil {
		t.Fatal("accepted ZIP inside input")
	}
}

func TestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tmp := t.TempDir()
	dst := filepath.Join(tmp, "new.zip")
	if err := Create(ctx, tmp, dst); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestInvalidZIP(t *testing.T) {
	tmp := t.TempDir()
	file := filepath.Join(tmp, "broken.zip")
	if err := os.WriteFile(file, []byte("not a ZIP"), 0600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(tmp, "out")
	if err := Extract(context.Background(), file, dst); err == nil {
		t.Fatal("accepted invalid ZIP")
	}
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestMetadataLimits(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"CON", "folder/PRN.txt", "trailing.", "", ".", "file:name"} {
		if validName(name) {
			t.Errorf("accepted %q", name)
		}
	}
	for _, name := range []string{"folder/пример.txt", "a/b-01.txt"} {
		if !validName(name) {
			t.Errorf("rejected %q", name)
		}
	}
	f := func(name string, size uint64) *zip.File {
		return &zip.File{FileHeader: zip.FileHeader{Name: name, UncompressedSize64: size}}
	}
	for _, entries := range [][]*zip.File{{f("report", MaxUnpacked+1)}, {f("file", 0), f("FILE", 0)}, {f("report", 0), f("report/item", 0)}} {
		if _, err := validate(ctx, entries); err == nil {
			t.Errorf("invalid metadata accepted")
		}
	}
}

func TestPublishNew(t *testing.T) {
	tmp := t.TempDir()
	a, b := filepath.Join(tmp, "a"), filepath.Join(tmp, "b")
	for p, body := range map[string]string{a: "new", b: "existing"} {
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := publishNew(a, b); err == nil {
		t.Fatal("replace not blocked")
	}
	if bytes, err := os.ReadFile(b); err != nil || string(bytes) != "existing" {
		t.Fatal("destination changed")
	}
}
