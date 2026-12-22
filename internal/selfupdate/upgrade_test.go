package selfupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type entry struct {
	name string
	typ  byte
	body string
}

func tgz(t *testing.T, es ...entry) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	for _, e := range es {
		h := &tar.Header{Name: e.name, Typeflag: e.typ, Mode: 0o755, Size: int64(len(e.body))}
		if e.typ != tar.TypeReg {
			h.Size, h.Linkname = 0, "/bin/sh"
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.body)); e.typ == tar.TypeReg && err != nil {
			t.Fatal(err)
		}
	}
	if tw.Close() != nil || zw.Close() != nil {
		t.Fatal("tgz")
	}
	return b.Bytes()
}

// fakeRelease is a fake release server: files by name, served under /v1.0.0/.
type fakeRelease struct {
	files map[string][]byte
	asked []string
}

func (r *fakeRelease) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.asked = append(r.asked, req.URL.Path)
	b, ok := r.files[strings.TrimPrefix(req.URL.Path, "/v1.0.0/")]
	if !ok {
		http.NotFound(w, req)
		return
	}
	_, _ = w.Write(b)
}

func TestFetch(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	key := wire([]byte("ssh-ed25519"), pub)
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	sign := func(priv ed25519.PrivateKey, sums []byte) []byte {
		return armor("SSHSIG", 1, key, Namespace, "sha512", signWith(priv, Namespace, "sha512", sums), nil)
	}
	sum := func(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
	const name = "gtix_1.0.0_linux_arm64.tar.gz"
	good := tgz(t, entry{"LICENSE", tar.TypeReg, "MIT"}, entry{"gtix", tar.TypeReg, "the new gtix"})
	other := tgz(t, entry{"gtix", tar.TypeReg, "darwin"})

	// a release as published: every archive listed and signed; change sets one part
	build := func(change func(files map[string][]byte)) *fakeRelease {
		sums := []byte(sum(other) + "  gtix_1.0.0_darwin_arm64.tar.gz\n" + sum(good) + "  " + name + "\n")
		files := map[string][]byte{"checksums.txt": sums, "checksums.txt.sig": sign(priv, sums), name: good, "gtix_1.0.0_darwin_arm64.tar.gz": other}
		if change != nil {
			change(files)
		}
		return &fakeRelease{files: files}
	}
	fetch := func(r *fakeRelease, version string) ([]byte, error) {
		srv := httptest.NewServer(r)
		defer srv.Close()
		u := &Upgrader{Base: srv.URL, Client: srv.Client(), GOOS: "linux", GOARCH: "arm64", Key: key}
		return u.Fetch(context.Background(), version)
	}
	resign := func(files map[string][]byte) { files["checksums.txt.sig"] = sign(priv, files["checksums.txt"]) }
	withArchive := func(a []byte) func(map[string][]byte) {
		return func(files map[string][]byte) {
			files[name] = a
			files["checksums.txt"] = []byte(sum(a) + "  " + name + "\n")
			resign(files)
		}
	}

	if bin, err := fetch(build(nil), "v1.0.0"); err != nil || string(bin) != "the new gtix" {
		t.Fatalf("a good release: %q, %v", bin, err)
	}
	if _, err := fetch(build(func(f map[string][]byte) { delete(f, "checksums.txt.sig") }), "v1.0.0"); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("unsigned: %v", err)
	}
	if _, err := fetch(build(func(f map[string][]byte) { delete(f, "checksums.txt") }), "v1.0.0"); !errors.Is(err, ErrNoRelease) {
		t.Fatalf("no files: %v", err)
	}
	r := build(nil)
	if _, err := fetch(r, "v1.0.0;rm"); err == nil || len(r.asked) != 0 {
		t.Fatalf("an invalid version: %v, asked %v", err, r.asked)
	}
	for what, change := range map[string]func(map[string][]byte){
		"signed with another key": func(f map[string][]byte) { f["checksums.txt.sig"] = sign(otherPriv, f["checksums.txt"]) },
		"checksums changed after signing": func(f map[string][]byte) {
			f["checksums.txt"] = bytes.Replace(f["checksums.txt"], []byte(sum(good)), []byte(sum(other)), 1)
		},
		"another archive": func(f map[string][]byte) { f[name] = other },
		"not listed": func(f map[string][]byte) {
			f["checksums.txt"] = []byte(sum(other) + "  gtix_1.0.0_darwin_arm64.tar.gz\n")
			resign(f)
		},
		"listed twice": func(f map[string][]byte) {
			f["checksums.txt"] = append(f["checksums.txt"], []byte(sum(good)+"  "+name+"\n")...)
			resign(f)
		},
		"an unexpected line": func(f map[string][]byte) { f["checksums.txt"] = append(f["checksums.txt"], "# note\n"...); resign(f) },
		"no final newline": func(f map[string][]byte) {
			f["checksums.txt"] = bytes.TrimSuffix(f["checksums.txt"], []byte("\n"))
			resign(f)
		},
		"another version's signed checksums": func(f map[string][]byte) { // a replay of v0.9.0's
			f["checksums.txt"] = []byte(sum(good) + "  gtix_0.9.0_linux_arm64.tar.gz\n")
			resign(f)
		},
		"the archive missing":   func(f map[string][]byte) { delete(f, name) },
		"gtix a symlink":        withArchive(tgz(t, entry{"gtix", tar.TypeSymlink, ""})),
		"gtix twice":            withArchive(tgz(t, entry{"gtix", tar.TypeReg, "a"}, entry{"gtix", tar.TypeReg, "b"})),
		"gtix only in a folder": withArchive(tgz(t, entry{"bin/gtix", tar.TypeReg, "a"})),
		"gtix empty":            withArchive(tgz(t, entry{"gtix", tar.TypeReg, ""})),
		"not a gzip":            withArchive([]byte("plain")),
		"checksums.txt too large": func(f map[string][]byte) { // valid and signed, but over the cap
			for i := 0; len(f["checksums.txt"]) <= maxSums; i++ {
				f["checksums.txt"] = append(f["checksums.txt"], fmt.Sprintf("%s  gtix_1.0.0_os%d_arm64.tar.gz\n", sum(other), i)...)
			}
			resign(f)
		},
	} {
		if bin, err := fetch(build(change), "v1.0.0"); err == nil || errors.Is(err, ErrUnsigned) || errors.Is(err, ErrNoRelease) {
			t.Errorf("%s: %q, %v", what, bin, err)
		}
	}
}

func TestNoDowngrade(t *testing.T) {
	req := func(u string) *http.Request { p, _ := url.Parse(u); return &http.Request{URL: p} }
	if noDowngrade(req("http://evil/x"), []*http.Request{req("https://github.com/x")}) == nil {
		t.Fatal("followed a redirect from https to http")
	}
	if noDowngrade(req("https://objects.githubusercontent.com/x"), []*http.Request{req("https://github.com/x")}) != nil {
		t.Fatal("refused an https redirect")
	}
}

func TestReplace(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "gtix")
	if err := os.WriteFile(bin, []byte("old"), 0o751); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(bin, link); err != nil {
		t.Fatal(err)
	}
	if err := Replace(link, []byte("new")); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(bin)
	st, _ := os.Stat(bin)
	lst, _ := os.Lstat(link)
	if string(b) != "new" || st.Mode().Perm() != 0o751 || lst.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("replaced: %q, mode %v, link kept %v", b, st.Mode(), lst.Mode())
	}
	if os.Getuid() != 0 { // a folder gtix cannot write: a clear refusal, nothing left behind
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(dir, 0o755)
		err := Replace(bin, []byte("newer"))
		if err == nil || !strings.Contains(err.Error(), "cannot write in") {
			t.Fatalf("an unwritable folder: %v", err)
		}
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// a rename that fails (over a folder that is not empty): the temporary file is removed
	busy := filepath.Join(dir, "busy")
	if err := os.MkdirAll(filepath.Join(busy, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if Replace(busy, []byte("new")) == nil {
		t.Fatal("replaced a folder")
	}
	es, _ := os.ReadDir(dir)
	if len(es) != 3 {
		t.Fatalf("left behind: %v", fmt.Sprint(es))
	}
}
