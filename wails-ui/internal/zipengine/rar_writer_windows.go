package zipengine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

var ErrWinRARNeeded = errors.New("для создания RAR установите WinRAR в стандартную папку Program Files")

func winRAR() string {
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_ProgramFiles, windows.FOLDERID_ProgramFilesX86} {
		dir, err := windows.KnownFolderPath(id, 0)
		if err != nil {
			continue
		}
		exe := filepath.Join(dir, "WinRAR", "Rar.exe")
		if info, err := os.Lstat(exe); err == nil && info.Mode().IsRegular() {
			return exe
		}
	}
	return ""
}

func CanCreateRAR() bool { return winRAR() != "" }

func CreateRAR(ctx context.Context, source, destination string) error {
	tool := winRAR()
	if tool == "" {
		return ErrWinRARNeeded
	}
	return createRARWithTool(ctx, tool, source, destination)
}

// The private tool parameter is used by tests with the official Rar.exe.
// Production never resolves Rar.exe from PATH or inside an archive.
func createRARWithTool(ctx context.Context, tool, source, destination string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return errors.New("выберите файл или папку, не ссылку")
	}
	source, err = filepath.EvalSymlinks(source)
	if err != nil {
		return err
	}
	source, err = filepath.Abs(source)
	if err != nil {
		return err
	}
	dst, err := filepath.Abs(destination)
	if err != nil {
		return err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(dst))
	if err != nil {
		return err
	}
	dst = filepath.Join(parent, filepath.Base(dst))
	if !strings.EqualFold(filepath.Ext(dst), ".rar") {
		return errors.New("имя архива должно заканчиваться на .rar")
	}
	if rel, err := filepath.Rel(source, dst); info.IsDir() && err == nil && filepath.IsLocal(rel) {
		return errors.New("сохраняйте архив вне исходной папки")
	}
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return errors.New("архив с таким именем уже существует")
		}
		return err
	}
	stage, err := os.MkdirTemp(parent, ".smartarchive-create-rar-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	work := filepath.Join(stage, "input")
	if err := os.Mkdir(work, 0700); err != nil {
		return err
	}
	manifest, err := snapshotRARSource(ctx, source, work, info)
	if err != nil {
		return err
	}
	name := filepath.Base(source)
	temp := filepath.Join(stage, "payload.rar")
	cmd := exec.CommandContext(ctx, tool, "a", "-ma5", "-cfg-", "-r", "-inul", "--", temp, ".\\"+name)
	cmd.Dir = work
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	for _, kv := range cmd.Environ() {
		if key, _, _ := strings.Cut(kv, "="); !strings.EqualFold(key, "RAR") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("WinRAR не создал архив: %w", err)
	}
	list, err := ListRAR(ctx, temp, "")
	if err != nil {
		return err
	}
	for _, e := range list {
		expected, ok := manifest[e.Name]
		if !ok || expected.Directory != e.Directory || expected.Bytes != e.Bytes {
			return errors.New("содержимое RAR не совпало с источником")
		}
		delete(manifest, e.Name)
	}
	if len(manifest) != 0 {
		return errors.New("не все исходные файлы или папки попали в RAR")
	}
	if err := TestRAR(ctx, temp, ""); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return publishNew(temp, dst)
}

func snapshotRARSource(ctx context.Context, source, dest string, info fs.FileInfo) (map[string]Entry, error) {
	base := filepath.Base(source)
	if !validName(base) {
		return nil, errors.New("неподдерживаемое имя источника")
	}
	srcRoot := source
	if !info.IsDir() {
		srcRoot = filepath.Dir(source)
	}
	src, err := os.OpenRoot(srcRoot)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	result := make(map[string]Entry)
	var total uint64
	add := func(path, dst string, i fs.FileInfo) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(result) >= MaxEntries || !validName(dst) {
			return errors.New("слишком много файлов или неподдерживаемое имя")
		}
		local, err := filepath.Localize(dst)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, local)
		e := Entry{Name: dst, Directory: i.IsDir()}
		if i.IsDir() {
			if err := os.Mkdir(target, 0700); err != nil {
				return err
			}
		} else {
			if !i.Mode().IsRegular() || i.Size() < 0 || uint64(i.Size()) > MaxUnpacked-total {
				return fmt.Errorf("неподдерживаемый или слишком большой файл %q", dst)
			}
			e.Bytes = uint64(i.Size())
			in, err := src.FS().Open(path)
			if err != nil {
				return err
			}
			defer in.Close()
			current, err := in.Stat()
			if err != nil {
				return err
			}
			if !current.Mode().IsRegular() || !os.SameFile(i, current) {
				return errors.New("исходный файл изменился")
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			if err := errors.Join(copyExact(ctx, out, in, e.Bytes), out.Close()); err != nil {
				return err
			}
			total += e.Bytes
		}
		result[dst] = e
		return nil
	}
	if !info.IsDir() {
		return result, add(base, base, info)
	}
	err = fs.WalkDir(src.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		i, err := d.Info()
		if err != nil {
			return err
		}
		if name == "." {
			return add(name, base, i)
		}
		return add(name, base+"/"+name, i)
	})
	return result, err
}
