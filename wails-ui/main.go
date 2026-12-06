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
	Path      string
	Name      string
	Entries   []zipengine.Entry
	Count     int
	Encrypted bool
	Locked    bool
	Format    string
}
type App struct {
	ctx     context.Context
	mu      sync.Mutex
	current *Archive
	initial string
	source  string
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
	return readArchivePassword(ctx, p, "")
}

func readArchivePassword(ctx context.Context, p, password string) (*Archive, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	a, e := filepath.Abs(p)
	if e != nil {
		return nil, e
	}
	format := strings.ToLower(strings.TrimPrefix(filepath.Ext(a), "."))
	if format != "zip" && format != "rar" {
		return nil, errors.New("Поддерживаются ZIP и RAR.")
	}
	st, e := os.Stat(a)
	if e != nil {
		return nil, e
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("Выберите обычный файл архива.")
	}
	var entries []zipengine.Entry
	if format == "rar" {
		entries, e = zipengine.ListRAR(ctx, a, password)
		if errors.Is(e, zipengine.ErrPasswordRequired) && password == "" {
			return &Archive{Path: a, Name: filepath.Base(a), Format: format, Encrypted: true, Locked: true, Entries: []zipengine.Entry{}}, nil
		}
	} else {
		entries, e = zipengine.List(ctx, a)
	}
	if e != nil {
		return nil, e
	}
	if entries == nil {
		entries = []zipengine.Entry{}
	}
	result := &Archive{Path: a, Name: filepath.Base(a), Entries: entries, Count: len(entries), Format: format}
	for _, entry := range entries {
		result.Encrypted = result.Encrypted || entry.Encrypted
	}
	return result, nil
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
	p, e := wr.OpenFileDialog(a.ctx, wr.OpenDialogOptions{Title: "Выберите архив ZIP или RAR", DefaultDirectory: downloads(), Filters: []wr.FileFilter{{DisplayName: "ZIP и RAR (*.zip; *.rar)", Pattern: "*.zip;*.rar"}}})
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

// UnlockArchive displays metadata for a protected RAR without retaining the password.
func (a *App) UnlockArchive(password string) (*Archive, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.current == nil || a.current.Format != "rar" {
		return nil, errors.New("сначала откройте RAR")
	}
	if password == "" {
		return nil, zipengine.ErrPasswordRequired
	}
	v, err := readArchivePassword(a.ctx, a.current.Path, password)
	if err != nil {
		return nil, err
	}
	a.current = v
	return v, nil
}

func (a *App) CanCreateRAR() bool { return zipengine.CanCreateRAR() }

// ChooseSource confines creation to a source selected through Windows' dialog.
func (a *App) ChooseSource(folder bool) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	dir := downloads()
	if a.source != "" {
		previous := filepath.Dir(a.source)
		if info, err := os.Stat(previous); err == nil && info.IsDir() {
			dir = previous
		}
	}
	o := wr.OpenDialogOptions{DefaultDirectory: dir}
	var p string
	var err error
	if folder {
		o.Title = "Выберите папку для архива"
		p, err = wr.OpenDirectoryDialog(a.ctx, o)
	} else {
		o.Title = "Выберите файл для архива"
		p, err = wr.OpenFileDialog(a.ctx, o)
	}
	if err != nil || p == "" {
		return "", err
	}
	info, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	if (folder && !info.IsDir()) || (!folder && !info.Mode().IsRegular()) {
		return "", errors.New("Выберите обычный файл или папку, не ссылку.")
	}
	a.source = p
	return p, nil
}

func createPassword(protected bool, password, confirm string) (string, error) {
	if !protected {
		return "", nil
	}
	if password != confirm {
		return "", errors.New("Пароли не совпадают.")
	}
	if err := zipengine.ValidateNewPassword(password); err != nil {
		return "", err
	}
	return password, nil
}

// CreateArchive saves to a native file-picker destination. The backend never
// trusts the WebView to choose an arbitrary input or output path.
func (a *App) CreateArchive(format string, protected bool, password, confirm string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.source == "" {
		return "", errors.New("Сначала выберите файл или папку.")
	}
	if format != "zip" && format != "rar" {
		return "", errors.New("выберите формат ZIP или RAR")
	}
	if format == "rar" {
		if protected {
			return "", errors.New("создание RAR с паролем пока недоступно; выберите ZIP")
		}
		if !zipengine.CanCreateRAR() {
			return "", zipengine.ErrWinRARNeeded
		}
	}
	ext := "." + format
	label := strings.ToUpper(format)
	password, err := createPassword(protected, password, confirm)
	if err != nil {
		return "", err
	}
	dest, err := wr.SaveFileDialog(a.ctx, wr.SaveDialogOptions{
		Title: "Сохранить архив " + label, DefaultDirectory: filepath.Dir(a.source),
		DefaultFilename: filepath.Base(a.source) + ext,
		Filters:         []wr.FileFilter{{DisplayName: label + "-архивы (*" + ext + ")", Pattern: "*" + ext}},
	})
	if err != nil || dest == "" {
		return "", err
	}
	if filepath.Ext(dest) == "" {
		dest += ext
	}
	if !strings.EqualFold(filepath.Ext(dest), ext) {
		return "", fmt.Errorf("имя архива должно заканчиваться на %s", ext)
	}
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Minute)
	defer cancel()
	if format == "rar" {
		err = zipengine.CreateRAR(ctx, a.source, dest)
	} else {
		err = zipengine.CreateWithPassword(ctx, a.source, dest, password)
	}
	if err != nil {
		return "", err
	}
	return dest, nil
}

func (a *App) Verify(password string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.current == nil {
		return errors.New("Сначала откройте ZIP.")
	}
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Minute)
	defer cancel()
	if a.current.Format == "rar" {
		return zipengine.TestRAR(ctx, a.current.Path, password)
	}
	return zipengine.TestWithPassword(ctx, a.current.Path, password)
}
func extractNew(ctx context.Context, p string) (string, error) {
	return extractNewWithPassword(ctx, p, "")
}

func extractNewWithPassword(ctx context.Context, p, password string) (string, error) {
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
		var err error
		if strings.EqualFold(filepath.Ext(p), ".rar") {
			err = zipengine.ExtractRAR(ctx, p, d, password)
		} else {
			err = zipengine.ExtractWithPassword(ctx, p, d, password)
		}
		if err != nil {
			return "", err
		}
		return d, nil
	}
	return "", errors.New("Слишком много папок с таким именем.")
}
func (a *App) Extract(password string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.current == nil {
		return "", errors.New("Сначала откройте ZIP.")
	}
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Minute)
	defer cancel()
	return extractNewWithPassword(ctx, a.current.Path, password)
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
