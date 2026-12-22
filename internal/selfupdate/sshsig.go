package selfupdate

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

// releaseKey is the public key that signs releases (release/allowed_signers): the checksums of
// a release are trusted only when it signed them.
const releaseKey = "AAAAC3NzaC1lZDI1NTE5AAAAIFx8Kny3wrNSik/eKUyXUDx82oo+8bZMf3xE3RM49S5e"

// Namespace is the purpose a release signature is made for (ssh-keygen -Y sign -n).
const Namespace = "gtix-release"

// VerifyRelease says whether sig, an armored SSH signature, signs msg for Namespace with the
// release key.
func VerifyRelease(sig, msg []byte) error {
	key, err := base64.StdEncoding.DecodeString(releaseKey)
	if err != nil {
		return err
	}
	return verifySSHSIG(sig, msg, Namespace, key)
}

// verifySSHSIG checks an armored SSH signature (the SSHSIG format of OpenSSH's PROTOCOL.sshsig)
// over msg, strictly: version 1, the namespace, a known hash, an Ed25519 key equal to key (the
// wire form: "ssh-ed25519" and 32 bytes), and nothing more than the format holds.
func verifySSHSIG(armored, msg []byte, namespace string, key []byte) error {
	const begin, end = "-----BEGIN SSH SIGNATURE-----", "-----END SSH SIGNATURE-----"
	text := strings.TrimSpace(string(armored))
	if !strings.HasPrefix(text, begin) || !strings.HasSuffix(text, end) {
		return errors.New("signature: not an SSH signature")
	}
	body := strings.Join(strings.Fields(text[len(begin):len(text)-len(end)]), "")
	blob, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return fmt.Errorf("signature: %w", err)
	}
	r := &reader{b: blob}
	magic := r.bytes(6)
	version := r.uint32()
	pub := r.string()
	ns := r.string()
	_ = r.string() // reserved
	hash := r.string()
	sigBlob := r.string()
	switch {
	case r.err != nil || len(r.b) != 0:
		return errors.New("signature: malformed")
	case string(magic) != "SSHSIG" || version != 1:
		return errors.New("signature: not version 1 of the SSHSIG format")
	case string(ns) != namespace:
		return fmt.Errorf("signature: made for %q, not %q", ns, namespace)
	case !bytes.Equal(pub, key):
		return errors.New("signature: not made with the release key")
	}
	pk := &reader{b: pub}
	if string(pk.string()) != "ssh-ed25519" || len(pk.string()) != ed25519.PublicKeySize || pk.err != nil || len(pk.b) != 0 {
		return errors.New("signature: the release key is not an Ed25519 key")
	}
	sr := &reader{b: sigBlob}
	alg, raw := sr.string(), sr.string()
	if sr.err != nil || len(sr.b) != 0 || string(alg) != "ssh-ed25519" || len(raw) != ed25519.SignatureSize {
		return errors.New("signature: malformed Ed25519 signature")
	}
	var digest []byte
	switch string(hash) {
	case "sha512":
		d := sha512.Sum512(msg)
		digest = d[:]
	case "sha256":
		d := sha256.Sum256(msg)
		digest = d[:]
	default:
		return fmt.Errorf("signature: unknown hash %q", hash)
	}
	signed := append([]byte("SSHSIG"), wire(ns, nil, hash, digest)...)
	if !ed25519.Verify(ed25519.PublicKey(pub[len(pub)-ed25519.PublicKeySize:]), signed, raw) {
		return errors.New("signature: does not verify")
	}
	return nil
}

// wire is SSH's encoding of strings: each with its length before it.
func wire(ss ...[]byte) []byte {
	var b []byte
	for _, s := range ss {
		b = binary.BigEndian.AppendUint32(b, uint32(len(s)))
		b = append(b, s...)
	}
	return b
}

// reader reads SSH's wire encoding; the first error sticks.
type reader struct {
	b   []byte
	err error
}

func (r *reader) bytes(n int) []byte {
	if r.err != nil || n < 0 || n > len(r.b) {
		r.err = errors.New("short")
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *reader) uint32() uint32 {
	b := r.bytes(4)
	if b == nil {
		return 0
	}
	return binary.BigEndian.Uint32(b)
}

func (r *reader) string() []byte {
	n := r.uint32()
	if n > uint32(len(r.b)) {
		r.err = errors.New("short")
		return nil
	}
	return r.bytes(int(n))
}
