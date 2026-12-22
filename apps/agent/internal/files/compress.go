package files

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// packer adds one directory, regular file or symlink to an archive. It
// reports false for an entry the format cannot hold.
type packer interface {
	add(name, p string, info fs.FileInfo) (bool, error)
	Close() error
}

// compress packs files and directories into dest: .zip, or .tar.gz / .tgz.
// It returns how many entries were left out (symlinks in a zip, sockets…).
func compress(paths []string, dest string) (skipped int, err error) {
	lower := strings.ToLower(dest)
	isTar := strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz")
	if !isTar && !strings.HasSuffix(lower, ".zip") {
		return 0, errors.New("file nén phải có đuôi .zip hoặc .tar.gz")
	}
	if len(paths) == 0 {
		return 0, errors.New("chưa chọn file nào để nén")
	}
	if _, err := os.Lstat(dest); err == nil {
		return 0, fmt.Errorf("%s đã tồn tại", dest)
	}
	f, err := os.CreateTemp(path.Dir(dest), tmpPrefix+"*")
	if err != nil {
		return 0, err
	}
	tmp := filepath.ToSlash(f.Name())
	defer os.Remove(tmp)
	defer f.Close() // a second Close after the checked one is harmless

	var pk packer
	if isTar {
		gz := gzip.NewWriter(f)
		pk = &tarPacker{gz: gz, tw: tar.NewWriter(gz)}
	} else {
		pk = &zipPacker{zip.NewWriter(f)}
	}
	for _, raw := range paths {
		src := clean(raw)
		n, err := packTree(pk, src, tmp)
		if err != nil {
			return 0, err
		}
		skipped += n
	}
	if err := pk.Close(); err != nil {
		return 0, err
	}
	if err := f.Chmod(0o644); err != nil {
		return 0, err
	}
	if err := f.Close(); err != nil {
		return 0, err
	}
	// Link instead of rename: it fails if dest appeared in the meantime.
	if err := os.Link(tmp, dest); err != nil {
		return 0, err
	}
	return skipped, nil
}

func packTree(pk packer, src, exclude string) (skipped int, err error) {
	base := path.Dir(src)
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if stopped.Load() {
			return errStopped
		}
		p = filepath.ToSlash(p)
		if p == exclude {
			return nil
		}
		name := strings.TrimPrefix(strings.TrimPrefix(p, base), "/")
		if name == "" {
			return nil // the home itself
		}
		// Opening a FIFO would wait forever for a writer.
		if !d.IsDir() && !d.Type().IsRegular() && d.Type()&fs.ModeSymlink == 0 {
			skipped++
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		ok, err := pk.add(name, p, info)
		if !ok && err == nil {
			skipped++
		}
		return err
	})
	return skipped, err
}

func copyInto(w io.Writer, p string) error {
	in, err := os.Open(p)
	if err != nil {
		return err
	}
	defer in.Close()
	_, err = io.Copy(w, stoppable{in})
	return err
}

type zipPacker struct{ *zip.Writer }

func (z *zipPacker) add(name, p string, info fs.FileInfo) (bool, error) {
	if info.Mode()&fs.ModeSymlink != 0 {
		return false, nil
	}
	hdr, err := zip.FileInfoHeader(info)
	if err != nil {
		return false, err
	}
	hdr.Name = name
	if info.IsDir() {
		hdr.Name += "/"
		_, err = z.CreateHeader(hdr)
		return true, err
	}
	hdr.Method = zip.Deflate
	w, err := z.CreateHeader(hdr)
	if err != nil {
		return false, err
	}
	return true, copyInto(w, p)
}

type tarPacker struct {
	gz *gzip.Writer
	tw *tar.Writer
}

func (t *tarPacker) Close() error { return errors.Join(t.tw.Close(), t.gz.Close()) }

func (t *tarPacker) add(name, p string, info fs.FileInfo) (bool, error) {
	link := ""
	if info.Mode()&fs.ModeSymlink != 0 {
		var err error
		if link, err = os.Readlink(p); err != nil {
			return false, err
		}
	}
	hdr, err := tar.FileInfoHeader(info, link)
	if err != nil {
		return false, err
	}
	hdr.Name = name
	if info.IsDir() {
		hdr.Name += "/"
	}
	hdr.Uname, hdr.Gname = "", ""
	if err := t.tw.WriteHeader(hdr); err != nil {
		return false, err
	}
	if info.Mode().IsRegular() {
		return true, copyInto(t.tw, p)
	}
	return true, nil
}
