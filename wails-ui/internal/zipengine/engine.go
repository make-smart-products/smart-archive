// Package zipengine implements the local ZIP operations used by the CLI.
package zipengine

import (
	"context"
	"encoding/binary"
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

	zip "go.foxforensics.eu/go-zip/zip"
)

const MaxEntries = 100000
const MaxUnpacked uint64 = 16 << 30

// The AES reader authenticates the ciphertext before exposing data. Bound its
// per-entry working set; leave headroom for deflate's worst-case expansion.
const MaxAESCompressed uint64 = 128 << 20
const MaxAESInput uint64 = 120 << 20

var ErrPasswordRequired = errors.New("введите пароль архива")
var ErrInvalidPassword = errors.New("неверный пароль или повреждённый зашифрованный файл")

type Entry struct {
	Name      string
	Bytes     uint64
	Directory bool
	Encrypted bool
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
		encrypted := f.IsEncrypted()
		if !encrypted && hasAESField(f.Extra) {
			return nil, errors.New("повреждён флаг шифрования ZIP")
		}
		if encrypted {
			if err := validateAES(f, dir); err != nil {
				return nil, fmt.Errorf("%q: %w", name, err)
			}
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
		e := Entry{Name: name, Bytes: f.UncompressedSize64, Directory: dir, Encrypted: encrypted}
		seen[key] = e
		entries = append(entries, e)
	}
	return entries, nil
}

func hasAESField(extra []byte) bool {
	for len(extra) >= 4 {
		id, n := binary.LittleEndian.Uint16(extra), int(binary.LittleEndian.Uint16(extra[2:]))
		if id == 0x9901 {
			return true
		}
		if n > len(extra)-4 {
			return false
		}
		extra = extra[4+n:]
	}
	return false
}

func validateAES(f *zip.File, dir bool) error {
	if dir || f.Flags&((1<<6)|(1<<13)) != 0 {
		return errors.New("поддерживается только WinZip AES-256")
	}
	extra, found := f.Extra, false
	for len(extra) >= 4 {
		id, n := binary.LittleEndian.Uint16(extra), int(binary.LittleEndian.Uint16(extra[2:]))
		if n > len(extra)-4 {
			return errors.New("повреждён заголовок ZIP")
		}
		data := extra[4 : 4+n]
		if id == 0x9901 {
			if found || len(data) != 7 || (data[0] != 1 && data[0] != 2) ||
				data[1] != 0 || string(data[2:4]) != "AE" || data[4] != 3 ||
				binary.LittleEndian.Uint16(data[5:]) != f.Method {
				return errors.New("поддерживается только WinZip AES-256")
			}
			found = true
		}
		extra = extra[4+n:]
	}
	if !found || f.CompressedSize64 < 28 {
		return errors.New("поддерживается только WinZip AES-256")
	}
	if f.CompressedSize64 > MaxAESCompressed {
		return errors.New("зашифрованная запись превышает 128 МиБ в сжатом виде")
	}
	return nil
}

// ValidateNewPassword is for creation only. Reading also accepts short
// passwords used by other tools.
func ValidateNewPassword(password string) error {
	if !utf8.ValidString(password) || len(password) > 1024 ||
		utf8.RuneCountInString(strings.TrimSpace(password)) < 12 ||
		strings.IndexFunc(password, unicode.IsControl) >= 0 {
		return errors.New("пароль должен содержать не менее 12 символов без управляющих знаков")
	}
	return nil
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

func readEntry(ctx context.Context, d io.Writer, f *zip.File, password string) error {
	if f.IsEncrypted() {
		if password == "" {
			return ErrPasswordRequired
		}
		if len(password) > 1024 {
			return ErrInvalidPassword
		}
		f.SetPassword(password)
		// Keep authenticated buffering enabled. Do not emit plaintext before MAC verification.
	}
	src, err := f.Open()
	if err != nil {
		return archiveReadError(err)
	}
	defer src.Close()
	return archiveReadError(copyExact(ctx, d, src, f.UncompressedSize64))
}

func archiveReadError(err error) error {
	if errors.Is(err, zip.ErrPassword) || errors.Is(err, zip.ErrAuthentication) || errors.Is(err, zip.ErrDecryption) {
		return ErrInvalidPassword
	}
	return err
}

// Test reads every regular entry to EOF.
func Test(ctx context.Context, filename string) error {
	return TestWithPassword(ctx, filename, "")
}

func TestWithPassword(ctx context.Context, filename, password string) error {
	z, entries, err := inspect(ctx, filename)
	if err != nil {
		return err
	}
	defer z.Close()
	for i, e := range entries {
		if !e.Directory {
			if err := readEntry(ctx, io.Discard, z.File[i], password); err != nil {
				return fmt.Errorf("%q: %w", e.Name, err)
			}
		}
	}
	return ctx.Err()
}

// Extract publishes a new directory after all entries have passed verification.
func Extract(ctx context.Context, filename, dest string) error {
	return ExtractWithPassword(ctx, filename, dest, "")
}

func ExtractWithPassword(ctx context.Context, filename, dest, password string) error {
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
		writeErr := readEntry(ctx, out, z.File[i], password)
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

// Create adds a regular file or the contents of a directory to a new ZIP.
func Create(ctx context.Context, source, filename string) error {
	return CreateWithPassword(ctx, source, filename, "")
}

func CreateWithPassword(ctx context.Context, source, filename, password string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if password != "" {
		if err := ValidateNewPassword(password); err != nil {
			return err
		}
	}
	original, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !original.IsDir() && !original.Mode().IsRegular() {
		return errors.New("выберите обычный файл или папку, не ссылку")
	}
	source, err = filepath.EvalSymlinks(source)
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
	if rel, err := filepath.Rel(source, filename); original.IsDir() && err == nil && filepath.IsLocal(rel) {
		return errors.New("place ZIP outside the source directory")
	}
	if _, err := os.Lstat(filename); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return fmt.Errorf("destination already exists: %q", filename)
		}
		return err
	}
	rootPath := source
	if !original.IsDir() {
		rootPath = filepath.Dir(source)
	}
	root, err := os.OpenRoot(rootPath)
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
	count, regularCount := 0, 0
	appendEntry := func(name string, d fs.DirEntry, walkErr error) error {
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
		if password != "" && uint64(i.Size()) > MaxAESInput {
			return fmt.Errorf("%q: лимит файла при создании ZIP с паролем — 120 МиБ", name)
		}
		regularCount++
		total += uint64(i.Size())
		h.Method = zip.Deflate
		s, err := root.FS().Open(name)
		if err != nil {
			return err
		}
		defer s.Close()
		opened, err := s.Stat()
		if err != nil {
			return err
		}
		if !opened.Mode().IsRegular() || !os.SameFile(i, opened) {
			return fmt.Errorf("исходный файл изменился: %q", name)
		}
		var dst io.Writer
		if password == "" {
			dst, err = w.CreateHeader(h)
		} else {
			dst, err = w.Encrypt(name, password, zip.AES256Encryption)
		}
		if err != nil {
			return err
		}
		return copyExact(ctx, dst, s, uint64(i.Size()))
	}
	var walkErr error
	if original.IsDir() {
		walkErr = fs.WalkDir(root.FS(), ".", appendEntry)
	} else {
		walkErr = appendEntry(filepath.Base(source), fs.FileInfoToDirEntry(original), nil)
	}
	if walkErr == nil && password != "" && regularCount == 0 {
		walkErr = errors.New("в папке нет файлов для шифрования")
	}
	if err := errors.Join(walkErr, w.Close(), out.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := TestWithPassword(ctx, out.Name(), password); err != nil {
		return err
	}
	return publishNew(out.Name(), filename)
}
