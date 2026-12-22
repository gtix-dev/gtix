package selfupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Size caps on what a release download may be.
const (
	maxSums    = 64 << 10
	maxSig     = 16 << 10
	maxArchive = 64 << 20
	maxBinary  = 256 << 20
)

// The ways a release can be missing; anything else that fails is a refusal.
var (
	ErrNoRelease = errors.New("the release has no files yet (it may still be being built)")
	ErrUnsigned  = errors.New("the release is not signed yet")
)

// Upgrader downloads a release and checks it: the checksums signed with the release key, the
// archive for this system listed in them, the binary taken from it.
type Upgrader struct {
	Base         string       // where releases are: Base/<version>/<file>
	Client       *http.Client // nil: a client that follows no redirect from https to http
	GOOS, GOARCH string       // "": this system's
	Key          []byte       // nil: the release key (tests use another)
}

// NewUpgrader is the Upgrader gtix uses: GitHub's release downloads.
func NewUpgrader() *Upgrader {
	return &Upgrader{Base: "https://github.com/gtix-dev/gtix/releases/download"}
}

// archiveName is the archive of version for goos and goarch, as GoReleaser names it.
func archiveName(version, goos, goarch string) string {
	return fmt.Sprintf("gtix_%s_%s_%s.tar.gz", strings.TrimPrefix(version, "v"), goos, goarch)
}

var sumLine = regexp.MustCompile(`^([0-9a-f]{64})  (gtix_[0-9]+\.[0-9]+\.[0-9]+_[a-z0-9]+_[a-z0-9]+\.tar\.gz)$`)

// Fetch downloads the gtix binary of version for this system and verifies it; it returns the
// binary only when every check passed.
func (u *Upgrader) Fetch(ctx context.Context, version string) ([]byte, error) {
	if !Valid(version) {
		return nil, fmt.Errorf("not a release version: %q", version)
	}
	goos, goarch := u.GOOS, u.GOARCH
	if goos == "" {
		goos, goarch = runtime.GOOS, runtime.GOARCH
	}
	sums, err := u.get(ctx, version, "checksums.txt", maxSums)
	if errors.Is(err, errNotFound) {
		return nil, fmt.Errorf("%s: %w", version, ErrNoRelease)
	}
	if err != nil {
		return nil, err
	}
	sig, err := u.get(ctx, version, "checksums.txt.sig", maxSig)
	if errors.Is(err, errNotFound) {
		return nil, fmt.Errorf("%s: %w", version, ErrUnsigned)
	}
	if err != nil {
		return nil, err
	}
	if u.Key != nil {
		err = verifySSHSIG(sig, sums, Namespace, u.Key)
	} else {
		err = VerifyRelease(sig, sums)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: checksums.txt: %w", version, err)
	}
	name := archiveName(version, goos, goarch)
	want, err := sumOf(sums, name)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", version, err)
	}
	archive, err := u.get(ctx, version, name, maxArchive)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if got := sha256.Sum256(archive); hex.EncodeToString(got[:]) != want {
		return nil, fmt.Errorf("%s: the checksum does not match the signed one", name)
	}
	return binaryOf(archive)
}

// sumOf is the checksum the signed checksums.txt gives name; every line must be a checksum
// line of a release archive, and name listed once.
func sumOf(sums []byte, name string) (string, error) {
	if len(sums) == 0 || sums[len(sums)-1] != '\n' {
		return "", errors.New("checksums.txt: not a list of lines")
	}
	var found []string
	for _, l := range strings.Split(string(sums[:len(sums)-1]), "\n") {
		m := sumLine.FindStringSubmatch(l)
		if m == nil {
			return "", fmt.Errorf("checksums.txt: an unexpected line %q", l)
		}
		if m[2] == name {
			found = append(found, m[1])
		}
	}
	if len(found) != 1 {
		return "", fmt.Errorf("no release for this system (%s) in checksums.txt", name)
	}
	return found[0], nil
}

// binaryOf takes the regular file gtix from the top of a release archive.
func binaryOf(archive []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("the archive: %w", err)
	}
	tr := tar.NewReader(zr)
	var bin []byte
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("the archive: %w", err)
		}
		if h.Name != "gtix" {
			continue
		}
		if h.Typeflag != tar.TypeReg || h.Size <= 0 || h.Size > maxBinary || bin != nil {
			return nil, errors.New("the archive: gtix is not one regular file of a sensible size")
		}
		if bin, err = io.ReadAll(io.LimitReader(tr, h.Size+1)); err != nil || int64(len(bin)) != h.Size {
			return nil, errors.New("the archive: gtix is cut short")
		}
	}
	if bin == nil {
		return nil, errors.New("the archive has no gtix")
	}
	return bin, nil
}

var errNotFound = errors.New("not found")

// get downloads Base/version/file, at most limit bytes.
func (u *Upgrader) get(ctx context.Context, version, file string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.Base+"/"+version+"/"+file, nil)
	if err != nil {
		return nil, err
	}
	resp, err := u.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, errNotFound
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("%s: %s", file, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s: larger than a release file can be", file)
	}
	return b, nil
}

func (u *Upgrader) client() *http.Client {
	if u.Client != nil {
		return u.Client
	}
	return &http.Client{Timeout: 5 * time.Minute, CheckRedirect: noDowngrade}
}

// noDowngrade follows redirects, but not from https to anything else.
func noDowngrade(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("too many redirects")
	}
	if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return errors.New("a redirect away from https")
	}
	return nil
}

// Replace puts bin in place of the file at path (symlinks followed) in one step: written next
// to it, with its permissions, then renamed over it, so that it is never half written and a
// running gtix keeps the file it started from.
func Replace(path string, bin []byte) (err error) {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	st, err := os.Stat(target)
	if err != nil {
		return err
	}
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".gtix-upgrade-*")
	if err != nil {
		return fmt.Errorf("cannot write in %s (%w): install gtix where you can write, or upgrade it as its owner", dir, err)
	}
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(bin); err != nil {
		return err
	}
	if err = tmp.Chmod(st.Mode().Perm()); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}
