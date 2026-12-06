package zipengine

import (
	stdzip "archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const fixturePassword = "Fixture-only 2026 Password"

func TestCreateFileAndFolder(t *testing.T) {
	for _, folder := range []bool{false, true} {
		for _, encrypted := range []bool{false, true} {
			name := map[bool]string{true: "folder", false: "file"}[folder] + map[bool]string{true: "/aes", false: "/plain"}[encrypted]
			t.Run(name, func(t *testing.T) {
				ctx, base := context.Background(), t.TempDir()
				input := filepath.Join(base, "папка & пример")
				if err := os.Mkdir(input, 0700); err != nil {
					t.Fatal(err)
				}
				n := "файл & один.txt"
				target := filepath.Join(input, n)
				contents := []byte("проверка содержимого")
				if err := os.WriteFile(target, contents, 0600); err != nil {
					t.Fatal(err)
				}
				if folder {
					if err := os.WriteFile(filepath.Join(input, "нулевой.bin"), nil, 0600); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(filepath.Join(input, "пустая"), 0700); err != nil {
						t.Fatal(err)
					}
				}
				source := target
				if folder {
					source = input
				}
				password := ""
				if encrypted {
					password = fixturePassword
				}
				output := filepath.Join(base, "результат.zip")
				if err := CreateWithPassword(ctx, source, output, password); err != nil {
					t.Fatal(err)
				}
				published, err := os.ReadFile(output)
				if err != nil {
					t.Fatal(err)
				}
				if err := CreateWithPassword(ctx, source, output, password); err == nil {
					t.Fatal("overwrote archive")
				}
				after, err := os.ReadFile(output)
				if err != nil || !bytes.Equal(published, after) {
					t.Fatal("changed existing archive")
				}
				entries, err := List(ctx, output)
				if err != nil {
					t.Fatal(err)
				}
				expected := 1
				if folder {
					expected = 3
				}
				if len(entries) != expected {
					t.Fatal(entries)
				}
				for _, e := range entries {
					if !e.Directory && e.Encrypted != encrypted {
						t.Fatalf("wrong flags: %+v", e)
					}
				}
				if encrypted {
					if err := Test(ctx, output); !errors.Is(err, ErrPasswordRequired) {
						t.Fatalf("missing password: %v", err)
					}
					dest := filepath.Join(base, "wrong")
					if err := ExtractWithPassword(ctx, output, dest, "different password"); !errors.Is(err, ErrInvalidPassword) {
						t.Fatalf("wrong password: %v", err)
					}
					if _, err := os.Lstat(dest); !os.IsNotExist(err) {
						t.Fatalf("unexpected destination: %v", err)
					}
					r, err := stdzip.OpenReader(output)
					if err != nil {
						t.Fatal(err)
					}
					defer r.Close()
					for _, f := range r.File {
						if !f.FileInfo().IsDir() && (f.Method != 99 || f.Flags&1 == 0) {
							t.Fatalf("not an encrypted WinZip entry: %+v", f.FileHeader)
						}
					}
				}
				if err := TestWithPassword(ctx, output, password); err != nil {
					t.Fatal(err)
				}
				dist := filepath.Join(base, "extracted")
				if err := ExtractWithPassword(ctx, output, dist, password); err != nil {
					t.Fatal(err)
				}
				actual, err := os.ReadFile(filepath.Join(dist, n))
				if err != nil || !bytes.Equal(actual, contents) {
					t.Fatalf("payload %q %v", actual, err)
				}
				if folder {
					if info, err := os.Stat(filepath.Join(dist, "пустая")); err != nil || !info.IsDir() {
						t.Fatalf("empty folder missing: %v", err)
					}
				}
			})
		}
	}
}

func TestAESCreationLimits(t *testing.T) {
	ctx, base := context.Background(), t.TempDir()
	empty := filepath.Join(base, "empty")
	if err := os.Mkdir(empty, 0700); err != nil {
		t.Fatal(err)
	}
	z := filepath.Join(base, "out.zip")
	if err := CreateWithPassword(ctx, empty, z, fixturePassword); err == nil {
		t.Fatal("encrypted empty folder accepted")
	}
	f := filepath.Join(base, "payload.bin")
	if err := os.WriteFile(f, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := CreateWithPassword(ctx, f, z, "short"); err == nil {
		t.Fatal("short password accepted")
	}
	if err := os.Truncate(f, int64(MaxAESInput)+1); err != nil {
		t.Fatal(err)
	}
	if err := CreateWithPassword(ctx, f, z, fixturePassword); err == nil {
		t.Fatal("input cap not enforced")
	}
	if _, err := os.Lstat(z); !os.IsNotExist(err) {
		t.Fatalf("archive unexpectedly present: %v", err)
	}
}

func TestSevenZipAESInterop(t *testing.T) {
	bin := os.Getenv("SMARTARCHIVE_TEST_7ZIP")
	if bin == "" {
		t.Skip("set path to standalone 7-Zip")
	}
	ctx, base := context.Background(), t.TempDir()
	payload := []byte("cross-tool verification")
	input := filepath.Join(base, "Тест & файл.txt")
	if err := os.WriteFile(input, payload, 0600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(base, "smart.zip")
	if err := CreateWithPassword(ctx, input, out, fixturePassword); err != nil {
		t.Fatal(err)
	}
	testTool := func(args ...string) {
		t.Helper()
		c := exec.Command(bin, args...)
		c.Dir = base
		if b, err := c.CombinedOutput(); err != nil {
			t.Fatalf("7-Zip: %v\n%s", err, b)
		}
	}
	fromSmart := filepath.Join(base, "from-smart")
	testTool("t", "-p"+fixturePassword, out)
	testTool("x", "-p"+fixturePassword, "-o"+fromSmart, out)
	if b, err := os.ReadFile(filepath.Join(fromSmart, filepath.Base(input))); err != nil || !bytes.Equal(b, payload) {
		t.Fatalf("external read: %v", err)
	}
	fromSeven := filepath.Join(base, "external.zip")
	testTool("a", "-tzip", "-mcu=on", "-mem=AES256", "-p"+fixturePassword, fromSeven, filepath.Base(input))
	if err := TestWithPassword(ctx, fromSeven, fixturePassword); err != nil {
		t.Fatal(err)
	}
	dist := filepath.Join(base, "from-seven")
	if err := ExtractWithPassword(ctx, fromSeven, dist, fixturePassword); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dist, filepath.Base(input))); err != nil || !bytes.Equal(b, payload) {
		t.Fatalf("Smart Archive read: %v", err)
	}
}
