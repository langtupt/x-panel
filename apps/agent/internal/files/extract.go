package files

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/bzip2"
	"compress/flate"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/unicode/norm"
)

const maxExtractSize = 20 << 30

var (
	errTooBig  = errors.New("dữ liệu giải nén quá lớn (tối đa 20 GB)")
	errDamaged = errors.New("file nén bị hỏng hoặc chưa tải lên xong, hãy tải lại file nén rồi thử lại; chưa giải nén gì")
)

// extract unpacks .zip, .tar, .tar.gz/.tgz, .tar.bz2 into destDir. Everything
// is unpacked and verified (sizes, checksums) in a hidden staging directory
// first and then moved into place, so the result is all or nothing. Entry
// names cannot leave destDir. It returns the number of entries left out
// (links and special files).
func extract(archive, destDir string) (skipped int, err error) {
	if _, err := regular(archive); err != nil {
		return 0, err
	}
	firstNew := missingFrom(destDir)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return 0, err
	}
	defer func() {
		if err != nil && firstNew != "" {
			removeEmptyDirs(destDir, firstNew)
		}
	}()
	stage, err := os.MkdirTemp(destDir, stagingPrefix+"*")
	if errors.Is(err, fs.ErrPermission) {
		// The home itself belongs to root: stage in the account's ~/tmp,
		// which is on the same filesystem.
		stage, err = os.MkdirTemp("/tmp", stagingPrefix+"*")
	}
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(stage)

	x := &extractor{stage: stage, budget: maxExtractSize}
	if err := x.unpack(archive); err != nil {
		return 0, damaged(err)
	}
	if err := checkMerge(stage, destDir); err != nil {
		return 0, err
	}
	return x.skipped, merge(stage, destDir)
}

// missingFrom returns the topmost directory of p that does not exist yet.
func missingFrom(p string) string {
	missing := ""
	for {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			return missing
		}
		missing = p
		p = path.Dir(p)
	}
}

func removeEmptyDirs(from, to string) {
	for p := from; os.Remove(p) == nil && p != to; p = path.Dir(p) {
	}
}

// damaged turns the decoders' errors into one the customer understands.
func damaged(err error) error {
	var bz bzip2.StructuralError
	var fl flate.CorruptInputError
	for _, e := range []error{zip.ErrFormat, zip.ErrChecksum, tar.ErrHeader, gzip.ErrHeader, gzip.ErrChecksum, io.ErrUnexpectedEOF, io.EOF} {
		if errors.Is(err, e) {
			return errDamaged
		}
	}
	if errors.As(err, &bz) || errors.As(err, &fl) {
		return errDamaged
	}
	return err
}

type extractor struct {
	stage   string
	budget  int64
	skipped int
}

func (x *extractor) unpack(archive string) error {
	lower := strings.ToLower(archive)
	if strings.HasSuffix(lower, ".zip") {
		return x.zip(archive)
	}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 1<<16)
	switch {
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		gz, err := gzip.NewReader(br)
		if err != nil {
			return err
		}
		if err := x.tar(gz); err != nil {
			return err
		}
		// The tar ends before gzip's checksum: read on so it is verified.
		_, err = io.Copy(io.Discard, io.LimitReader(stoppable{gz}, maxExtractSize))
		if errors.Is(err, gzip.ErrHeader) {
			return nil // padding after a complete archive
		}
		return err
	case strings.HasSuffix(lower, ".tar.bz2"), strings.HasSuffix(lower, ".tbz2"):
		return x.tar(bzip2.NewReader(br))
	case strings.HasSuffix(lower, ".tar"):
		return x.tar(br)
	}
	return errors.New("chỉ hỗ trợ .zip, .tar, .tar.gz, .tgz, .tar.bz2")
}

func (x *extractor) path(name string) string { return path.Join(x.stage, clean(name)) }

func (x *extractor) mkdir(name string) error {
	if err := os.MkdirAll(x.path(name), 0o755); err != nil {
		return fmt.Errorf("không tạo được thư mục %q trong file nén: %w", name, friendly(err))
	}
	return nil
}

func (x *extractor) file(name string, mode fs.FileMode, r io.Reader) error {
	if clean(name) == "/" {
		return errDamaged
	}
	if err := x.mkdir(path.Dir(clean(name))); err != nil {
		return err
	}
	if mode = mode.Perm(); mode == 0 {
		mode = 0o644
	}
	// The owner can always read and replace their own files.
	f, err := os.OpenFile(x.path(name), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode|0o600)
	if err != nil {
		return fmt.Errorf("không giải nén được %q: %w", name, friendly(err))
	}
	n, err := io.Copy(f, io.LimitReader(stoppable{r}, x.budget+1))
	x.budget -= n
	if err == nil && x.budget < 0 {
		err = errTooBig
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("không giải nén được %q: %w", name, friendly(err))
	}
	return nil
}

func (x *extractor) zip(archive string) error {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer zr.Close()

	// Look at the whole directory first: nothing is written for an archive
	// that cannot be unpacked completely.
	names := make([]string, len(zr.File))
	parents := map[string]bool{}
	var total uint64
	for i, zf := range zr.File {
		names[i] = zipName(zf)
		for p := path.Dir(clean(names[i])); p != "/" && !parents[p]; p = path.Dir(p) {
			parents[p] = true
		}
		if zf.Flags&1 != 0 {
			return errors.New("file zip có đặt mật khẩu: hãy nén lại không mật khẩu rồi tải lên")
		}
		if zf.Method != zip.Store && zf.Method != zip.Deflate {
			return fmt.Errorf("file zip dùng kiểu nén %d chưa được hỗ trợ (%q): hãy nén lại kiểu Deflate hoặc .tar.gz", zf.Method, names[i])
		}
		if zf.UncompressedSize64 > maxExtractSize {
			return errTooBig
		}
		if total += zf.UncompressedSize64; total > maxExtractSize {
			return errTooBig
		}
	}
	for i, zf := range zr.File {
		if stopped.Load() {
			return errStopped
		}
		name, mode := names[i], zf.Mode()
		// Windows tools write folders as "name\" and some write them as an
		// empty entry without any directory mark: both would become files.
		isDir := mode.IsDir() || strings.HasSuffix(name, "/") ||
			(zf.UncompressedSize64 == 0 && parents[clean(name)])
		switch {
		case isDir:
			if err := x.mkdir(name); err != nil {
				return err
			}
		case mode.IsRegular():
			rc, err := zf.Open()
			if err != nil {
				return err
			}
			err = x.file(name, mode, rc) // reads to the end: size and CRC are checked
			rc.Close()
			if err != nil {
				return err
			}
		default:
			x.skipped++
		}
	}
	return nil
}

func (x *extractor) tar(r io.Reader) error {
	tr := tar.NewReader(r)
	for {
		if stopped.Load() {
			return errStopped
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := decodeName(hdr.Name)
		switch hdr.Typeflag {
		case tar.TypeDir:
			err = x.mkdir(name)
		case tar.TypeReg:
			err = x.file(name, fs.FileMode(hdr.Mode), tr)
		case tar.TypeLink:
			// A second name of a file packed earlier. The staging directory
			// holds no symlinks, so the source is always one of its own files.
			err = x.hardlink(decodeName(hdr.Linkname), name)
		case tar.TypeXGlobalHeader:
		default:
			x.skipped++
		}
		if err != nil {
			return err
		}
	}
}

func (x *extractor) hardlink(from, name string) error {
	info, err := os.Lstat(x.path(from))
	if err != nil || !info.Mode().IsRegular() {
		x.skipped++
		return nil
	}
	if clean(from) == clean(name) {
		return nil
	}
	f, err := os.Open(x.path(from))
	if err != nil {
		return err
	}
	defer f.Close()
	return x.file(name, info.Mode(), f)
}

// zipName returns an entry's name with "/" separators, in UTF-8.
func zipName(zf *zip.File) string {
	name := zf.Name
	if !utf8.ValidString(name) || zf.NonUTF8 {
		if u := unicodePath(zf); u != "" {
			name = u
		} else {
			name = decodeName(name)
		}
	}
	return strings.ReplaceAll(name, `\`, "/")
}

// unicodePath reads the Info-ZIP Unicode Path extra field (0x7075), valid
// only while its checksum matches the plain name.
func unicodePath(zf *zip.File) string {
	for b := zf.Extra; len(b) >= 4; {
		id, size := binary.LittleEndian.Uint16(b), int(binary.LittleEndian.Uint16(b[2:]))
		b = b[4:]
		if size > len(b) {
			return ""
		}
		if id == 0x7075 && size > 5 && b[0] == 1 &&
			binary.LittleEndian.Uint32(b[1:]) == crc32.ChecksumIEEE([]byte(zf.Name)) && utf8.Valid(b[5:size]) {
			return string(b[5:size])
		}
		b = b[size:]
	}
	return ""
}

// decodeName converts names in a legacy code page. Such files could not be
// opened, renamed or deleted in the panel. Archives do not say which code
// page they use: bytes that are letters in the DOS code page 437 are read as
// that, anything else as Vietnamese Windows-1258.
func decodeName(name string) string {
	if utf8.ValidString(name) {
		return name
	}
	cm := charmap.CodePage437
	for i := 0; i < len(name); i++ {
		if c := name[i]; c > 0xa5 && c != 0xe1 {
			cm = charmap.Windows1258
			break
		}
	}
	s, err := cm.NewDecoder().String(name)
	if err != nil {
		return strings.ToValidUTF8(name, "_")
	}
	return norm.NFC.String(s)
}

// checkMerge finds conflicts before anything is moved into place.
func checkMerge(stage, dest string) error {
	entries, err := os.ReadDir(stage)
	if err != nil {
		return err
	}
	writable := false
	for _, e := range entries {
		to := path.Join(dest, e.Name())
		info, err := os.Stat(to)
		if !writable && (err != nil || !e.IsDir()) {
			// The home itself is read-only for its owner: say so now rather
			// than after part of the archive has been moved.
			f, perr := os.CreateTemp(dest, tmpPrefix+"*")
			if perr != nil {
				return fmt.Errorf("không ghi được vào %s: hãy giải nén vào thư mục khác, ví dụ /www", dest)
			}
			f.Close()
			os.Remove(f.Name())
			writable = true
		}
		if err != nil {
			if _, lerr := os.Lstat(to); errors.Is(lerr, fs.ErrNotExist) || (lerr == nil && !e.IsDir()) {
				continue // free, or a dangling link that a file replaces
			}
			return err
		}
		if info.IsDir() != e.IsDir() {
			if e.IsDir() {
				return fmt.Errorf("%s đang là file nhưng trong file nén là thư mục: xóa hoặc đổi tên nó rồi giải nén lại", to)
			}
			return fmt.Errorf("%s đang là thư mục nhưng trong file nén là file: xóa hoặc đổi tên nó rồi giải nén lại", to)
		}
		if e.IsDir() {
			if err := checkMerge(path.Join(stage, e.Name()), to); err != nil {
				return err
			}
		}
	}
	return nil
}

// merge moves the staged tree into dest: new directories in one rename,
// existing ones entry by entry; files replace files and keep their mode.
func merge(stage, dest string) error {
	entries, err := os.ReadDir(stage)
	if err != nil {
		return err
	}
	for _, e := range entries {
		from, to := path.Join(stage, e.Name()), path.Join(dest, e.Name())
		if info, err := os.Stat(to); err == nil {
			if e.IsDir() {
				if err := merge(from, to); err != nil {
					return err
				}
				continue
			}
			if err := os.Chmod(from, info.Mode().Perm()); err != nil {
				return err
			}
		}
		if err := os.Rename(from, to); err != nil {
			return friendly(err)
		}
	}
	return nil
}
