// Package encryption encrypts files with a shared key.
//
// Encrypted files are in the age format (https://age-encryption.org) with the key used as an
// age passphrase, so they can also be decrypted with the age CLI: `age --decrypt FILE`.
// The key is stretched with scrypt and the contents are encrypted and authenticated with
// ChaCha20-Poly1305, so a file encrypted with another key, or changed after encryption,
// does not decrypt.
package encryption

import (
	"errors"
	"fmt"
	"io"
	"os"

	"filippo.io/age"
)

// Ext is the file name extension of encrypted files.
const Ext = ".age"

const (
	// defaultWorkFactor is the scrypt work factor (log2 of its cost N) that age uses by
	// default, about a second on a modern machine.
	defaultWorkFactor = 18
	// filePerm is the mode of the files written. They can hold secrets.
	filePerm = 0o600
)

var (
	errEmptyKey          = errors.New("encryption key is empty")
	errInvalidWorkFactor = errors.New("invalid scrypt work factor")
	// ErrWrongKey is returned when a file was encrypted with another key, or was not
	// encrypted with a key at all.
	ErrWrongKey = errors.New("wrong encryption key")
)

type Encryptor struct {
	key        string
	workFactor int
}

type Option func(*Encryptor)

// WithWorkFactor sets the scrypt work factor, the log2 of its cost N, from 1 to 30.
// Files are encrypted with it, and files encrypted with a higher one are not decrypted.
// It lowers the cost in tests; the default is used otherwise.
func WithWorkFactor(logN int) Option {
	return func(e *Encryptor) {
		e.workFactor = logN
	}
}

func New(key string, opts ...Option) (*Encryptor, error) {
	if key == "" {
		return nil, errEmptyKey
	}
	e := &Encryptor{
		key:        key,
		workFactor: defaultWorkFactor,
	}
	for _, opt := range opts {
		opt(e)
	}
	if e.workFactor < 1 || e.workFactor > 30 {
		return nil, fmt.Errorf("%w: %d", errInvalidWorkFactor, e.workFactor)
	}
	return e, nil
}

// Encrypt writes src encrypted to dst.
func (e *Encryptor) Encrypt(dst io.Writer, src io.Reader) error {
	recipient, err := age.NewScryptRecipient(e.key)
	if err != nil {
		return err
	}
	recipient.SetWorkFactor(e.workFactor)
	w, err := age.Encrypt(dst, recipient)
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, src); err != nil {
		return err
	}
	// Close encrypts and writes the last chunk. Without it, or when it fails, the file is cut
	// short and does not decrypt.
	return w.Close()
}

// Decrypt writes src decrypted to dst. If src turns out to be changed or truncated partway,
// Decrypt returns an error after dst may have received the chunks before that point.
func (e *Encryptor) Decrypt(dst io.Writer, src io.Reader) error {
	identity, err := age.NewScryptIdentity(e.key)
	if err != nil {
		return err
	}
	// Refuse files that would cost more to decrypt than encrypting them did here, so that a
	// crafted file cannot make the decryption take minutes and gigabytes of memory.
	identity.SetMaxWorkFactor(e.workFactor)
	r, err := age.Decrypt(src, identity)
	if err != nil {
		if errors.Is(err, age.ErrIncorrectIdentity) {
			return fmt.Errorf("%w: %w", ErrWrongKey, err)
		}
		return err
	}
	_, err = io.Copy(dst, r)
	return err
}

// EncryptFile encrypts the file src into a new file dst.
func (e *Encryptor) EncryptFile(dst, src string) error {
	return transformFile(dst, src, e.Encrypt)
}

// DecryptFile decrypts the file src into a new file dst. On error, dst is removed, so that
// no partly decrypted file is left behind.
func (e *Encryptor) DecryptFile(dst, src string) error {
	return transformFile(dst, src, e.Decrypt)
}

func transformFile(dst, src string, transform func(io.Writer, io.Reader) error) (err error) {
	in, err := os.Open(src) // #nosec G304 -- the caller chooses which file to read
	if err != nil {
		return err
	}
	defer func() {
		_ = in.Close()
	}()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, filePerm) // #nosec G304
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); cerr != nil && err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(dst)
		}
	}()
	return transform(out, in)
}
