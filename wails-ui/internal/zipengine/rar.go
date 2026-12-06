package zipengine

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/nwaples/rardecode/v2"
)

var ErrRARVolumes = errors.New("многотомные RAR-архивы пока не поддерживаются")

func rarError(err error) error {
	switch {
	case errors.Is(err, rardecode.ErrArchiveEncrypted), errors.Is(err, rardecode.ErrArchivedFileEncrypted):
		return ErrPasswordRequired
	case errors.Is(err, rardecode.ErrBadPassword):
		return ErrInvalidPassword
	case errors.Is(err, rardecode.ErrMultiVolume):
		return ErrRARVolumes
	default:
		return err
	}
}

// Read from a single explicitly selected file only. Never open neighbouring volumes.
func walkRAR(ctx context.Context, filename, password string, visit func(Entry, io.Reader) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(password) > 1024 {
		return ErrInvalidPassword
	}
	f, err := os.Open(filename)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := bufio.NewReader(contextReader{ctx, f})
	magic, err := buf.Peek(7)
	if err != nil || !bytes.Equal(magic, []byte{'R', 'a', 'r', '!', 0x1a, 7, 0}) && !bytes.Equal(magic, []byte{'R', 'a', 'r', '!', 0x1a, 7, 1}) {
		return errors.New("это не обычный RAR-архив (SFX не поддерживается)")
	}
	opts := []rardecode.Option{rardecode.MaxDictionarySize(64 << 20), rardecode.MaxReadFileSize(int64(MaxUnpacked))}
	if password != "" {
		opts = append(opts, rardecode.Password(password))
	}
	r, err := rardecode.NewReader(buf, opts...)
	if err != nil {
		return rarError(err)
	}
	seen := make(map[string]Entry)
	dirs := make(map[string]string)
	var total uint64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		h, err := r.Next()
		if err == io.EOF {
			return ctx.Err()
		}
		if err != nil {
			return rarError(err)
		}
		if len(seen) >= MaxEntries {
			return errors.New("в RAR слишком много записей")
		}
		name := strings.TrimSuffix(h.Name, "/")
		dir := h.IsDir
		mode := h.Mode()
		if !validName(name) || h.LinkType != 0 || h.LinkTarget != "" ||
			(!mode.IsRegular() && !mode.IsDir()) || dir != mode.IsDir() ||
			h.UnKnownSize || h.UnPackedSize < 0 || (dir && h.UnPackedSize != 0) {
			return fmt.Errorf("неподдерживаемая запись RAR %q", h.Name)
		}
		key := strings.ToUpper(name)
		if _, ok := seen[key]; ok {
			return fmt.Errorf("повторяющееся имя в RAR %q", name)
		}
		if prev, ok := dirs[key]; ok && (!dir || prev != name) {
			return fmt.Errorf("конфликт имён в RAR %q", name)
		}
		for p := path.Dir(name); p != "."; p = path.Dir(p) {
			k := strings.ToUpper(p)
			if prev, ok := seen[k]; ok && (!prev.Directory || prev.Name != p) {
				return fmt.Errorf("конфликт имён в RAR %q", p)
			}
			if old, ok := dirs[k]; ok && old != p {
				return fmt.Errorf("конфликт имён в RAR %q", p)
			}
			dirs[k] = p
		}
		if uint64(h.UnPackedSize) > MaxUnpacked-total {
			return errors.New("превышен суммарный размер распаковки")
		}
		total += uint64(h.UnPackedSize)
		e := Entry{Name: name, Bytes: uint64(h.UnPackedSize), Directory: dir, Encrypted: h.HeaderEncrypted || h.Encrypted}
		seen[key] = e
		if err := visit(e, r); err != nil {
			return fmt.Errorf("%q: %w", name, rarError(err))
		}
	}
}

func ListRAR(ctx context.Context, file, password string) ([]Entry, error) {
	list := make([]Entry, 0)
	err := walkRAR(ctx, file, password, func(e Entry, _ io.Reader) error { list = append(list, e); return nil })
	if err != nil {
		return nil, err
	}
	return list, nil
}

func TestRAR(ctx context.Context, file, password string) error {
	return walkRAR(ctx, file, password, func(e Entry, r io.Reader) error {
		if e.Directory {
			return nil
		}
		return copyExact(ctx, io.Discard, r, e.Bytes)
	})
}

func ExtractRAR(ctx context.Context, file, dest, password string) error {
	dest, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return errors.New("папка назначения уже существует")
		}
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(dest), ".smartarchive-rar-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	root, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer root.Close()
	err = walkRAR(ctx, file, password, func(e Entry, r io.Reader) error {
		name, err := filepath.Localize(e.Name)
		if err != nil {
			return err
		}
		if e.Directory {
			return root.MkdirAll(name, 0700)
		}
		if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return err
		}
		out, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		return errors.Join(copyExact(ctx, out, r, e.Bytes), out.Close())
	})
	if err != nil {
		return err
	}
	if err := root.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return publishNew(stage, dest)
}
