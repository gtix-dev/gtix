package selfupdate

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"os"
	"strings"
	"testing"
)

// The key in the code is the one in release/allowed_signers.
func TestReleaseKeyIsTheAllowedSigner(t *testing.T) {
	b, err := os.ReadFile("../../release/allowed_signers")
	if err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(string(b))
	if len(f) != 4 || f[1] != `namespaces="`+Namespace+`"` || f[2] != "ssh-ed25519" || f[3] != releaseKey {
		t.Fatalf("release/allowed_signers %q does not name the embedded key for %s", b, Namespace)
	}
}

// armor makes an SSH signature the way ssh-keygen -Y sign does, with its parts chosen.
func armor(magic string, version uint32, pub []byte, ns, hash string, sig []byte, trailing []byte) []byte {
	blob := append([]byte(magic), 0, 0, 0, byte(version))
	blob = append(blob, wire(pub, []byte(ns), nil, []byte(hash), sig)...)
	blob = append(blob, trailing...)
	return []byte("-----BEGIN SSH SIGNATURE-----\n" + base64.StdEncoding.EncodeToString(blob) + "\n-----END SSH SIGNATURE-----\n")
}

func signWith(priv ed25519.PrivateKey, ns, hash string, msg []byte) []byte {
	d := sha512.Sum512(msg)
	return wire([]byte("ssh-ed25519"), ed25519.Sign(priv, append([]byte("SSHSIG"), wire([]byte(ns), nil, []byte(hash), d[:])...)))
}

func TestVerifySSHSIG(t *testing.T) {
	sums, err := os.ReadFile("testdata/checksums.txt")
	if err != nil {
		t.Fatal(err)
	}
	sig, err := os.ReadFile("testdata/checksums.txt.sig")
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyRelease(sig, sums); err != nil { // v0.2.0, signed by release/sign.sh
		t.Fatalf("the real v0.2.0 signature: %v", err)
	}
	tampered := bytes.Replace(sums, []byte("linux_amd64"), []byte("linux_amd65"), 1)
	if VerifyRelease(sig, tampered) == nil {
		t.Fatal("a changed checksums.txt verifies")
	}
	for i := 0; i < len(sig); i += 7 { // a flipped character anywhere in the armor
		b := bytes.Clone(sig)
		if b[i] == '\n' || b[i] == '-' {
			continue
		}
		b[i] ^= 1
		if VerifyRelease(b, sums) == nil {
			t.Fatalf("a signature changed at %d verifies", i)
		}
	}

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	key := wire([]byte("ssh-ed25519"), pub)
	msg := []byte("abc  gtix_1.0.0_linux_amd64.tar.gz\n")
	good := armor("SSHSIG", 1, key, Namespace, "sha512", signWith(priv, Namespace, "sha512", msg), nil)
	if err := verifySSHSIG(good, msg, Namespace, key); err != nil {
		t.Fatalf("a good test signature: %v", err)
	}
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	otherPub := wire([]byte("ssh-ed25519"), other.Public().(ed25519.PublicKey))
	for name, s := range map[string][]byte{
		"another namespace":       armor("SSHSIG", 1, key, "file", "sha512", signWith(priv, "file", "sha512", msg), nil),
		"another key":             armor("SSHSIG", 1, otherPub, Namespace, "sha512", signWith(other, Namespace, "sha512", msg), nil),
		"another key, ours named": armor("SSHSIG", 1, key, Namespace, "sha512", signWith(other, Namespace, "sha512", msg), nil),
		"version 2":               armor("SSHSIG", 2, key, Namespace, "sha512", signWith(priv, Namespace, "sha512", msg), nil),
		"bad magic":               armor("SSHSIH", 1, key, Namespace, "sha512", signWith(priv, Namespace, "sha512", msg), nil),
		"unknown hash":            armor("SSHSIG", 1, key, Namespace, "md5", signWith(priv, Namespace, "md5", msg), nil),
		"trailing data":           armor("SSHSIG", 1, key, Namespace, "sha512", signWith(priv, Namespace, "sha512", msg), []byte{0}),
		"trailing in the sig":     armor("SSHSIG", 1, key, Namespace, "sha512", append(signWith(priv, Namespace, "sha512", msg), 0), nil),
		"not armored":             []byte("ssh-ed25519 AAAA"),
		"truncated":               good[:len(good)-40],
	} {
		if verifySSHSIG(s, msg, Namespace, key) == nil {
			t.Errorf("%s: verifies", name)
		}
	}
}
