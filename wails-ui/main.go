package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/make-smart-products/smart-archive/internal/zipengine"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	wr "github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows"
)

//go:embed frontend/*
var files embed.FS

type Archive struct {
	Path    string
	Name    string
	Entries []zipengine.Entry
	Count   int
}
type App struct {
	ctx     context.Context
	mu      sync.Mutex
	current *Archive
	initial string
}

func downloads() string {
	if p, e := windows.KnownFolderPath(windows.FOLDERID_Downloads, 0); e == nil {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return p
		}
	}
	if h, e := os.UserHomeDir(); e == nil {
		if p := filepath.Join(h, "Downloads"); filepath.IsAbs(p) {
			if s, e := os.Stat(p); e == nil && s.IsDir() {
				return p
			}
		}
	}
	return ""
}
func readArchive(ctx context.Context, p string) (*Archive, error) {
	a, e := filepath.Abs(p)
	if e != nil {
		return nil, e
	}
	if !strings.EqualFold(filepath.Ext(a), ".zip") {
		return nil, errors.New("Поддерживаются только ZIP-архивы.")
	}
	st, e := os.Stat(a)
	if e != nil {
		return nil, e
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("Выберите обычный ZIP-файл.")
	}
	entries, e := zipengine.List(ctx, a)
	if e != nil {
		return nil, e
	}
	if entries == nil {
		entries = []zipengine.Entry{}
	}
	return &Archive{a, filepath.Base(a), entries, len(entries)}, nil
}
func (a *App) InitialArchive() (*Archive, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.initial != "" {
		p := a.initial
		a.initial = ""
		v, e := readArchive(a.ctx, p)
		if e != nil {
			return nil, e
		}
		a.current = v
	}
	return a.current, nil
}
func (a *App) ChooseArchive() (*Archive, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, e := wr.OpenFileDialog(a.ctx, wr.OpenDialogOptions{Title: "Выберите ZIP-архив", DefaultDirectory: downloads(), Filters: []wr.FileFilter{{DisplayName: "ZIP-архивы (*.zip)", Pattern: "*.zip"}}})
	if e != nil || p == "" {
		return nil, e
	}
	v, e := readArchive(a.ctx, p)
	if e != nil {
		return nil, e
	}
	a.current = v
	return v, nil
}
func (a *App) Verify() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.current == nil {
		return errors.New("Сначала откройте ZIP.")
	}
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Minute)
	defer cancel()
	return zipengine.Test(ctx, a.current.Path)
}
func extractNew(ctx context.Context, p string) (string, error) {
	base := strings.TrimSuffix(p, filepath.Ext(p)) + " - распаковано"
	for n := 1; n <= 10000; n++ {
		d := base
		if n > 1 {
			d = fmt.Sprintf("%s (%d)", base, n)
		}
		if _, e := os.Lstat(d); e == nil {
			continue
		} else if !errors.Is(e, os.ErrNotExist) {
			return "", e
		}
		if e := zipengine.Extract(ctx, p, d); e != nil {
			return "", e
		}
		return d, nil
	}
	return "", errors.New("Слишком много папок с таким именем.")
}
func (a *App) Extract() (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.current == nil {
		return "", errors.New("Сначала откройте ZIP.")
	}
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Minute)
	defer cancel()
	return extractNew(ctx, a.current.Path)
}
func main() {
	f, e := fs.Sub(files, "frontend")
	if e != nil {
		log.Fatal(e)
	}
	a := &App{}
	if len(os.Args) == 2 {
		a.initial = os.Args[1]
	}
	e = wails.Run(&options.App{
		Title: "Smart Archive", Width: 1000, Height: 680, MinWidth: 650, MinHeight: 460,
		AssetServer: &assetserver.Options{Assets: f},
		OnStartup:   func(ctx context.Context) { a.ctx = ctx }, Bind: []interface{}{a},
	})
	if e != nil {
		log.Fatal(e)
	}
}
