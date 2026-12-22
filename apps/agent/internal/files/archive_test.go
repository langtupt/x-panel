package files

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"hash/crc32"
	"io"
	"io/fs"
	"math/rand"
	"net/http/httputil"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"testing/iotest"
)

type entry struct {
	name, body string
	edit       func(*zip.FileHeader)
}

func makeZip(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.edit != nil {
			e.edit(h)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// box is a working directory with an archive in it.
func box(t *testing.T, name string, data []byte) (archive, dir string) {
	t.Helper()
	dir = filepath.ToSlash(t.TempDir())
	archive = dir + "/" + name
	if err := os.WriteFile(archive, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return archive, dir + "/out"
}

// tree lists dir as "path" → content; directories end in "/".
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			out[rel+"/"] = ""
			return nil
		}
		b, err := os.ReadFile(p)
		out[rel] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func wantTree(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	got := tree(t, dir)
	var diff []string
	for k, v := range want {
		if g, ok := got[k]; !ok || g != v {
			diff = append(diff, "missing or wrong: "+k)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			diff = append(diff, "unexpected: "+k)
		}
	}
	sort.Strings(diff)
	if len(diff) > 0 {
		t.Fatalf("%s\n%s", dir, strings.Join(diff, "\n"))
	}
}

var site = map[string]string{"index.php": "<?php", "css/": "", "css/a.css": "a{}", "img/": "", "img/x/": "", "img/x/1.txt": "one", "empty/": ""}

// Folders and files packed together, by tools that mark folders differently.
func TestExtractZipFolders(t *testing.T) {
	cases := map[string][]entry{
		"unix": {{name: "index.php", body: "<?php"}, {name: "css/"}, {name: "css/a.css", body: "a{}"},
			{name: "img/"}, {name: "img/x/"}, {name: "img/x/1.txt", body: "one"}, {name: "empty/"}},
		"windows backslashes": {{name: "index.php", body: "<?php"}, {name: `css\`}, {name: `css\a.css`, body: "a{}"},
			{name: `img\`}, {name: `img\x\`}, {name: `img\x\1.txt`, body: "one"}, {name: `empty\`}},
		"folders without a mark": {{name: "index.php", body: "<?php"}, {name: "css"}, {name: "css/a.css", body: "a{}"},
			{name: "img"}, {name: "img/x"}, {name: "img/x/1.txt", body: "one"}, {name: "empty/"}},
		"files before their folder": {{name: `img\x\1.txt`, body: "one"}, {name: `css\a.css`, body: "a{}"}, {name: `css`},
			{name: `img\x`}, {name: "index.php", body: "<?php"}, {name: `empty\`}},
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			archive, out := box(t, "a.zip", makeZip(t, entries...))
			if _, err := extract(archive, out); err != nil {
				t.Fatal(err)
			}
			wantTree(t, out, site)
		})
	}
}

func TestExtractKeepsGenuinelyEmptyFiles(t *testing.T) {
	archive, out := box(t, "a.zip", makeZip(t, entry{name: "a/.gitkeep"}, entry{name: "b", body: "b"}))
	if _, err := extract(archive, out); err != nil {
		t.Fatal(err)
	}
	wantTree(t, out, map[string]string{"a/": "", "a/.gitkeep": "", "b": "b"})
}

func random(n int) string {
	b := make([]byte, n)
	rand.New(rand.NewSource(1)).Read(b)
	return string(b)
}

// Nothing at all may be left behind by an archive that cannot be unpacked.
func TestExtractAllOrNothing(t *testing.T) {
	good := makeZip(t, entry{name: "a/1.txt", body: "one"}, entry{name: "b.bin", body: random(50000)})
	badCRC := bytes.Clone(good)
	badCRC[len(badCRC)/2] ^= 0xff
	encrypted := makeZip(t, entry{name: "a/1.txt", body: "one"}, entry{name: "s.txt", body: "x", edit: func(h *zip.FileHeader) { h.Flags |= 1 }})
	deflate64 := bytes.Clone(good)
	// The method field of the last central directory entry (offset 10).
	at := bytes.LastIndex(deflate64, []byte("PK\x01\x02"))
	binary.LittleEndian.PutUint16(deflate64[at+10:], 9)

	var tgz bytes.Buffer
	gz := gzip.NewWriter(&tgz)
	tw := tar.NewWriter(gz)
	for _, e := range []entry{{name: "a/1.txt", body: "one"}, {name: "b.bin", body: random(50000)}} {
		_ = tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.body)), Typeflag: tar.TypeReg})
		_, _ = io.WriteString(tw, e.body)
	}
	tw.Close()
	gz.Close()
	badSum := bytes.Clone(tgz.Bytes())
	badSum[len(badSum)-8] ^= 0xff

	for _, c := range []struct {
		name, file string
		data       []byte
		msg        string
	}{
		{"half uploaded zip", "a.zip", good[:len(good)/2], "hỏng"},
		{"damaged zip", "a.zip", badCRC, "hỏng"},
		{"empty zip file", "a.zip", nil, "hỏng"},
		{"password", "a.zip", encrypted, "mật khẩu"},
		{"unsupported method", "a.zip", deflate64, "kiểu nén 9"},
		{"half uploaded tar.gz", "a.tar.gz", tgz.Bytes()[:tgz.Len()/2], "hỏng"},
		{"tar.gz checksum", "a.tgz", badSum, "hỏng"},
	} {
		t.Run(c.name, func(t *testing.T) {
			archive, out := box(t, c.file, c.data)
			_, err := extract(archive, out+"/deep/er")
			if err == nil || !strings.Contains(err.Error(), c.msg) {
				t.Fatalf("error = %v, want %q", err, c.msg)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatalf("destination left behind: %v", err)
			}
			// Into an existing folder: its files are untouched.
			if err := os.MkdirAll(out+"/a", 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(out+"/a/1.txt", []byte("mine"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := extract(archive, out); err == nil {
				t.Fatal("no error")
			}
			wantTree(t, out, map[string]string{"a/": "", "a/1.txt": "mine"})
		})
	}
	stopped.Store(true)
	defer stopped.Store(false)
	archive, out := box(t, "a.zip", good)
	if _, err := extract(archive, out); err == nil {
		t.Fatal("stopped extraction reported success")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("stopped extraction left files")
	}
}

func TestExtractMergesAndReportsConflicts(t *testing.T) {
	archive, out := box(t, "a.zip", makeZip(t, entry{name: `d\new.txt`, body: "new"}, entry{name: `d\old.txt`, body: "v2"}, entry{name: "z", body: "file"}))
	_ = os.MkdirAll(out+"/d", 0o755)
	_ = os.WriteFile(out+"/d/old.txt", []byte("v1"), 0o644)
	_ = os.WriteFile(out+"/d/keep.txt", []byte("keep"), 0o644)
	_ = os.Mkdir(out+"/z", 0o755)
	if _, err := extract(archive, out); err == nil || !strings.Contains(err.Error(), "/z") {
		t.Fatalf("conflict not reported: %v", err)
	}
	wantTree(t, out, map[string]string{"d/": "", "d/old.txt": "v1", "d/keep.txt": "keep", "z/": ""})
	_ = os.Remove(out + "/z")
	if _, err := extract(archive, out); err != nil {
		t.Fatal(err)
	}
	wantTree(t, out, map[string]string{"d/": "", "d/old.txt": "v2", "d/new.txt": "new", "d/keep.txt": "keep", "z": "file"})
}

func TestExtractStaysInside(t *testing.T) {
	archive, out := box(t, "a.zip", makeZip(t, entry{name: "../../up.txt", body: "1"}, entry{name: `..\..\win.txt`, body: "2"},
		entry{name: "/abs.txt", body: "3"}, entry{name: "link", body: "/etc/passwd", edit: func(h *zip.FileHeader) { h.SetMode(fs.ModeSymlink | 0o777) }}))
	skipped, err := extract(archive, out)
	if err != nil || skipped != 1 {
		t.Fatalf("skipped %d, err %v", skipped, err)
	}
	wantTree(t, out, map[string]string{"up.txt": "1", "win.txt": "2", "abs.txt": "3"})
}

func TestExtractTarHardlinks(t *testing.T) {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	_ = tw.WriteHeader(&tar.Header{Name: "d/a", Mode: 0o644, Size: 3, Typeflag: tar.TypeReg})
	_, _ = tw.Write([]byte("abc"))
	_ = tw.WriteHeader(&tar.Header{Name: "d/b", Linkname: "d/a", Typeflag: tar.TypeLink})
	_ = tw.WriteHeader(&tar.Header{Name: "d/c", Linkname: "../../../etc/passwd", Typeflag: tar.TypeLink})
	_ = tw.WriteHeader(&tar.Header{Name: "d/s", Linkname: "a", Typeflag: tar.TypeSymlink})
	tw.Close()
	archive, out := box(t, "a.tar", b.Bytes())
	skipped, err := extract(archive, out)
	if err != nil || skipped != 2 {
		t.Fatalf("skipped %d, err %v", skipped, err)
	}
	wantTree(t, out, map[string]string{"d/": "", "d/a": "abc", "d/b": "abc"})
}

func TestZipNames(t *testing.T) {
	extra := func(raw, real string) []byte {
		b := binary.LittleEndian.AppendUint16(nil, 0x7075)
		b = binary.LittleEndian.AppendUint16(b, uint16(5+len(real)))
		b = append(b, 1)
		b = binary.LittleEndian.AppendUint32(b, crc32.ChecksumIEEE([]byte(raw)))
		return append(b, real...)
	}
	for _, c := range []struct {
		raw  string
		ext  []byte
		want string
	}{
		{"ảnh/logo.png", nil, "ảnh/logo.png"},
		{"caf\x82.txt", nil, "café.txt"},                      // CP437
		{"\xf0\xfd\xf5\xf2ng.txt", nil, "đượng.txt"},          // Windows-1258: đ ư ơ + dot below
		{"?.txt", extra("?.txt", "ảnh.txt"), "?.txt"},         // valid name: the field is not needed
		{"\x82.txt", extra("\x82.txt", "ảnh.txt"), "ảnh.txt"}, // Info-ZIP field wins
		{"\x82.txt", extra("stale", "ảnh.txt"), "é.txt"},      // checksum of another name
		{"\x82.txt", []byte{0x75, 0x70, 0xff, 0xff}, "é.txt"}, // damaged field
	} {
		if got := zipName(&zip.File{FileHeader: zip.FileHeader{Name: c.raw, Extra: c.ext}}); got != c.want {
			t.Errorf("%q: got %q, want %q", c.raw, got, c.want)
		}
	}
}

func TestCompressRoundTrip(t *testing.T) {
	for _, ext := range []string{".zip", ".tar.gz"} {
		dir := t.TempDir()
		t.Chdir(dir) // on Windows "/x" is relative to the current drive
		dir = filepath.ToSlash(strings.TrimPrefix(dir, filepath.VolumeName(dir)))
		for name, body := range site {
			p := filepath.Join(dir, "site", name)
			if strings.HasSuffix(name, "/") {
				_ = os.MkdirAll(p, 0o755)
				continue
			}
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			_ = os.WriteFile(p, []byte(body), 0o644)
		}
		dest := dir + "/site/self" + ext // inside the folder being packed
		if _, err := compress([]string{dir + "/site"}, dest); err != nil {
			t.Fatal(err)
		}
		if _, err := compress([]string{dir + "/site"}, dest); err == nil {
			t.Fatal("existing archive overwritten")
		}
		if _, err := extract(dest, dir+"/out"); err != nil {
			t.Fatal(err)
		}
		wantTree(t, dir+"/out/site", site)
	}
}

func TestUploadIsAtomic(t *testing.T) {
	dir := filepath.ToSlash(t.TempDir())
	send := func(body io.Reader) error {
		pr, pw := io.Pipe()
		done := make(chan error, 1)
		go func() { done <- upload(dir+"/f.zip", httputil.NewChunkedReader(pr)) }()
		_ = sendBody(pw, strings.NewReader(""), body)
		return <-done
	}
	if err := send(strings.NewReader("complete")); err != nil {
		t.Fatal(err)
	}
	dropped := io.MultiReader(strings.NewReader("half"), iotest.ErrReader(io.ErrUnexpectedEOF))
	if err := send(dropped); err == nil {
		t.Fatal("a dropped upload was accepted")
	}
	wantTree(t, dir, map[string]string{"f.zip": "complete"})
}
