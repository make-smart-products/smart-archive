package main

import (
	"archive/zip"
	"context"
	"github.com/make-smart-products/smart-archive/internal/zipengine"
	"os"
	"path/filepath"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "Загрузки & пример.zip")
	f, e := os.Create(p)
	if e != nil {
		t.Fatal(e)
	}
	z := zip.NewWriter(f)
	w, e := z.Create("Каталог/файл.txt")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = w.Write([]byte("payload")); e != nil {
		t.Fatal(e)
	}
	if e = z.Close(); e != nil {
		t.Fatal(e)
	}
	if e = f.Close(); e != nil {
		t.Fatal(e)
	}
	a, e := readArchive(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	if a.Count != 1 || a.Entries[0].Name != "Каталог/файл.txt" {
		t.Fatal(a)
	}
	if e = zipengine.Test(context.Background(), p); e != nil {
		t.Fatal(e)
	}
	one, e := extractNew(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	two, e := extractNew(context.Background(), p)
	if e != nil || one == two {
		t.Fatalf("second %q %v", two, e)
	}
	for _, o := range []string{one, two} {
		b, e := os.ReadFile(filepath.Join(o, "Каталог", "файл.txt"))
		if e != nil || string(b) != "payload" {
			t.Fatalf("contents %s %v", b, e)
		}
	}
	bad := filepath.Join(d, "bad.zip")
	if e = os.WriteFile(bad, []byte("broken"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = readArchive(context.Background(), bad); e == nil {
		t.Fatal("accepted broken ZIP")
	}
	if _, e = extractNew(context.Background(), bad); e == nil {
		t.Fatal("extracted broken ZIP")
	}
	if _, e = os.Stat(filepath.Join(d, "bad - распаковано")); !os.IsNotExist(e) {
		t.Fatal("published damaged folder")
	}
}

func TestCreatePasswordValidation(t *testing.T) {
	if password, err := createPassword(false, "ignore", "different"); err != nil || password != "" {
		t.Fatal("ordinary ZIP must not use a password")
	}
	if _, err := createPassword(true, "valid test pass", "different test pass"); err == nil {
		t.Fatal("password mismatch accepted")
	}
	if _, err := createPassword(true, "", ""); err == nil {
		t.Fatal("empty password accepted")
	}
	if password, err := createPassword(true, " тестовая фраза ", " тестовая фраза "); err != nil || password != " тестовая фраза " {
		t.Fatal("valid password changed")
	}
}
