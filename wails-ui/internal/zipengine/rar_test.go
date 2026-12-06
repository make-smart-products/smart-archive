package zipengine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func rarFixture(t *testing.T) (tool, base, dir, file string, payload []byte) {
	t.Helper()
	tool = os.Getenv("SMARTARCHIVE_TEST_RAR")
	if tool == "" {
		t.Skip("set path to official Rar.exe for independent fixtures")
	}
	base = t.TempDir()
	dir = filepath.Join(base, "Папка & пример")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file = filepath.Join(dir, "файл & QA.txt")
	payload = []byte("RAR round-trip only")
	if err := os.WriteFile(file, payload, 0600); err != nil {
		t.Fatal(err)
	}
	return
}

func TestRARCreationFileAndFolder(t *testing.T) {
	for _, folder := range []bool{false, true} {
		t.Run(map[bool]string{false: "file", true: "folder"}[folder], func(t *testing.T) {
			tool, base, dir, file, payload := rarFixture(t)
			src := file
			if folder {
				src = dir
				if err := os.Mkdir(filepath.Join(dir, "пустая"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			ctx := context.Background()
			archive := filepath.Join(base, "test.rar")
			if err := createRARWithTool(ctx, tool, src, archive); err != nil {
				t.Fatal(err)
			}
			original, err := os.ReadFile(archive)
			if err != nil {
				t.Fatal(err)
			}
			if err := createRARWithTool(ctx, tool, src, archive); err == nil {
				t.Fatal("RAR overwrite permitted")
			}
			if b, err := os.ReadFile(archive); err != nil || !bytes.Equal(b, original) {
				t.Fatal("changed existing archive")
			}
			dest := filepath.Join(base, "out")
			if err := ExtractRAR(ctx, archive, dest, ""); err != nil {
				t.Fatal(err)
			}
			inside := filepath.Base(file)
			if folder {
				inside = filepath.Join(filepath.Base(dir), inside)
				if fi, err := os.Stat(filepath.Join(dest, filepath.Base(dir), "пустая")); err != nil || !fi.IsDir() {
					t.Fatalf("empty folder lost: %v", err)
				}
			}
			if b, err := os.ReadFile(filepath.Join(dest, inside)); err != nil || !bytes.Equal(b, payload) {
				t.Fatalf("wrong extracted payload: %v", err)
			}
		})
	}
}

func TestRARPasswordAndOfficialCompatibility(t *testing.T) {
	tool, base, dir, file, expected := rarFixture(t)
	archive := filepath.Join(base, "sealed.rar")
	password := "Synthetic RAR Test Pass 2026"
	cmd := exec.Command(tool, "a", "-ma5", "-cfg-", "-hp"+password, archive, filepath.Base(file))
	cmd.Dir = dir
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("RAR fixture: %v %s", err, b)
	}
	ctx := context.Background()
	if _, err := ListRAR(ctx, archive, ""); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("no password: %v", err)
	}
	if err := TestRAR(ctx, archive, "wrong synthetic password"); !errors.Is(err, ErrInvalidPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	entries, err := ListRAR(ctx, archive, password)
	if err != nil || len(entries) != 1 || !entries[0].Encrypted || entries[0].Name != filepath.Base(file) {
		t.Fatalf("locked archive listing: %v %v", entries, err)
	}
	dest := filepath.Join(base, "after-wrong-password")
	if err := ExtractRAR(ctx, archive, dest, "bad"); err == nil {
		t.Fatal("wrong password worked")
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatalf("wrong password left a destination: %v", err)
	}
	if err := ExtractRAR(ctx, archive, dest, password); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, filepath.Base(file))); err != nil || !bytes.Equal(b, expected) {
		t.Fatalf("wrong payload: %v", err)
	}
}
