// Package zipengine implements the local ZIP operations used by the CLI.
package zipengine

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxEntries = 100000
const MaxUnpacked uint64 = 16 << 30

type Entry struct {
	Name      string
	Bytes     uint64
	Directory bool
}

func validName(name string) bool {
	if !utf8.ValidString(name) || !fs.ValidPath(name) || name == "." {
		return false
	}
	for _, p := range strings.Split(name, "/") {
		if p == "." || p == ".." || strings.TrimRight(p, " .") != p ||
			strings.ContainsAny(p, "\\:<>|?*\"") || strings.IndexFunc(p, unicode.IsControl) >= 0 ||
			!filepath.IsLocal(p) {
			return false
		}
		base, _, _ := strings.Cut(strings.ToUpper(p), ".")
		base = strings.TrimRight(base, " ")
		switch base {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
			return false
		}
		for _, pref := range []string{"COM", "LPT"} {
			if rest, ok := strings.CutPrefix(base, pref); ok && strings.Contains("123456789¹²³", rest) && len([]rune(rest)) == 1 {
				return false
			}
		}
	}
	return true
}

// List reads and validates metadata before reporting entries.
func List(ctx context.Context, filename string) ([]Entry, error) {
	z, entries, err := inspect(ctx, filename)
	if err != nil {
		return nil, err
	}
	defer z.Close()
	return entries, nil
}

func inspect(ctx context.Context, filename string) (*zip.ReadCloser, []Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	z, err := zip.OpenReader(filename)
	if err != nil {
		if z != nil {
			z.Close()
		}
		return nil, nil, err
	}
	entries, err := validate(ctx, z.File)
	if err != nil {
		z.Close()
		return nil, nil, err
	}
	return z, entries, nil
}

func validate(ctx context.Context, files []*zip.File) ([]Entry, error) {
	if len(files) > MaxEntries {
		return nil, errors.New("too many archive entries")
	}
	seen := make(map[string]Entry, len(files))
	dirs := make(map[string]string)
	entries := make([]Entry, 0, len(files))
	var total uint64
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dir := strings.HasSuffix(f.Name, "/")
		name := strings.TrimSuffix(f.Name, "/")
		mode := f.Mode()
		if !validName(name) || (!mode.IsRegular() && !mode.IsDir()) || mode.IsDir() != dir || (dir && f.UncompressedSize64 != 0) {
			return nil, fmt.Errorf("unsupported or unsafe archive entry %q", f.Name)
		}
		if f.Flags&1 != 0 {
			return nil, fmt.Errorf("encrypted entry is not supported: %q", name)
		}
		if f.Method != zip.Store && f.Method != zip.Deflate {
			return nil, fmt.Errorf("unsupported compression: %q", name)
		}
		key := strings.ToUpper(name)
		if _, ok := seen[key]; ok {
			return nil, fmt.Errorf("duplicate archive entry %q", name)
		}
		if prior, ok := dirs[key]; ok && (!dir || prior != name) {
			return nil, fmt.Errorf("archive path collision %q", name)
		}
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			pkey := strings.ToUpper(parent)
			if x, ok := seen[pkey]; ok && (!x.Directory || x.Name != parent) {
				return nil, fmt.Errorf("archive path collision %q", parent)
			}
			if prev, ok := dirs[pkey]; ok && prev != parent {
				return nil, fmt.Errorf("archive path collision %q", parent)
			}
			dirs[pkey] = parent
		}
		if f.UncompressedSize64 > MaxUnpacked-total {
			return nil, errors.New("unpacked size limit exceeded")
		}
		total += f.UncompressedSize64
		e := Entry{name, f.UncompressedSize64, dir}
		seen[key] = e
		entries = append(entries, e)
	}
	return entries, nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func copyExact(ctx context.Context, d io.Writer, s io.Reader, n uint64) error {
	written, err := io.Copy(d, io.LimitReader(contextReader{ctx, s}, int64(n)+1))
	if err != nil {
		return err
	}
	if uint64(written) != n {
		return errors.New("file size differs from declared size")
	}
	return ctx.Err()
}

func readEntry(ctx context.Context, d io.Writer, f *zip.File) error {
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	return copyExact(ctx, d, src, f.UncompressedSize64)
}

// Test reads every regular entry to EOF to verify its size and CRC.
func Test(ctx context.Context, filename string) error {
	z, entries, err := inspect(ctx, filename)
	if err != nil {
		return err
	}
	defer z.Close()
	for i, e := range entries {
		if !e.Directory {
			if err := readEntry(ctx, io.Discard, z.File[i]); err != nil {
				return fmt.Errorf("%q: %w", e.Name, err)
			}
		}
	}
	return ctx.Err()
}

// Extract publishes a new directory after all entries have passed verification.
func Extract(ctx context.Context, filename, dest string) error {
	z, entries, err := inspect(ctx, filename)
	if err != nil {
		return err
	}
	defer z.Close()
	dest, err = filepath.Abs(dest)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return fmt.Errorf("destination already exists: %q", dest)
		}
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(dest), ".smartarchive-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	root, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer root.Close()
	for i, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name, err := filepath.Localize(e.Name)
		if err != nil {
			return err
		}
		if e.Directory {
			if err := root.MkdirAll(name, 0700); err != nil {
				return err
			}
			continue
		}
		if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return err
		}
		out, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		writeErr := readEntry(ctx, out, z.File[i])
		closeErr := out.Close()
		if err := errors.Join(writeErr, closeErr); err != nil {
			return fmt.Errorf("%q: %w", e.Name, err)
		}
	}
	if err := root.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return publishNew(stage, dest)
}

// Create adds the contents of a source directory to a new ZIP file.
func Create(ctx context.Context, source, filename string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	source, err := filepath.EvalSymlinks(source)
	if err != nil {
		return err
	}
	source, err = filepath.Abs(source)
	if err != nil {
		return err
	}
	filename, err = filepath.Abs(filename)
	if err != nil {
		return err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(filename))
	if err != nil {
		return err
	}
	filename = filepath.Join(parent, filepath.Base(filename))
	if rel, err := filepath.Rel(source, filename); err == nil && filepath.IsLocal(rel) {
		return errors.New("place ZIP outside the source directory")
	}
	if _, err := os.Lstat(filename); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return fmt.Errorf("destination already exists: %q", filename)
		}
		return err
	}
	root, err := os.OpenRoot(source)
	if err != nil {
		return err
	}
	defer root.Close()
	out, err := os.CreateTemp(parent, ".smartarchive-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	defer out.Close()
	w := zip.NewWriter(out)
	var total uint64
	count := 0
	walkErr := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		count++
		if count > MaxEntries {
			return errors.New("too many input entries")
		}
		if !validName(name) {
			return fmt.Errorf("unsupported file name: %q", name)
		}
		i, err := d.Info()
		if err != nil {
			return err
		}
		if !i.Mode().IsRegular() && !i.IsDir() {
			return fmt.Errorf("only regular files and directories are supported: %q", name)
		}
		h, err := zip.FileInfoHeader(i)
		if err != nil {
			return err
		}
		h.Name = name
		if i.IsDir() {
			h.Name += "/"
			_, err = w.CreateHeader(h)
			return err
		}
		if i.Size() < 0 || uint64(i.Size()) > MaxUnpacked-total {
			return errors.New("unpacked size limit exceeded")
		}
		total += uint64(i.Size())
		h.Method = zip.Deflate
		s, err := root.FS().Open(name)
		if err != nil {
			return err
		}
		defer s.Close()
		dst, err := w.CreateHeader(h)
		if err != nil {
			return err
		}
		return copyExact(ctx, dst, s, uint64(i.Size()))
	})
	if err := errors.Join(walkErr, w.Close(), out.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := List(ctx, out.Name()); err != nil {
		return err
	}
	return publishNew(out.Name(), filename)
}
