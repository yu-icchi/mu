package encryption

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"filippo.io/age"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testWorkFactor keeps scrypt cheap in tests.
const testWorkFactor = 10

func newTestEncryptor(t *testing.T, key string) *Encryptor {
	t.Helper()
	e, err := New(key, WithWorkFactor(testWorkFactor))
	require.NoError(t, err)
	return e
}

func encrypt(t *testing.T, e *Encryptor, plain []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, e.Encrypt(&buf, bytes.NewReader(plain)))
	return buf.Bytes()
}

func TestNew(t *testing.T) {
	t.Parallel()
	e, err := New("key")
	require.NoError(t, err)
	assert.Equal(t, defaultWorkFactor, e.workFactor)

	_, err = New("")
	require.ErrorIs(t, err, errEmptyKey)

	_, err = New("key", WithWorkFactor(0))
	require.ErrorIs(t, err, errInvalidWorkFactor)
	_, err = New("key", WithWorkFactor(31))
	require.ErrorIs(t, err, errInvalidWorkFactor)
}

func TestEncryptor_EncryptDecrypt(t *testing.T) {
	t.Parallel()
	e := newTestEncryptor(t, "correct horse battery staple")
	// Larger than one 64 KiB chunk of the age payload.
	plain := bytes.Repeat([]byte("plan data with a secret\n"), 10000)

	encrypted := encrypt(t, e, plain)
	assert.True(t, bytes.HasPrefix(encrypted, []byte("age-encryption.org/v1\n-> scrypt ")))
	assert.NotContains(t, string(encrypted), "secret")

	var decrypted bytes.Buffer
	require.NoError(t, e.Decrypt(&decrypted, bytes.NewReader(encrypted)))
	assert.Equal(t, plain, decrypted.Bytes())

	// The age CLI decrypts it with the key as the passphrase.
	identity, err := age.NewScryptIdentity("correct horse battery staple")
	require.NoError(t, err)
	r, err := age.Decrypt(bytes.NewReader(encrypted), identity)
	require.NoError(t, err)
	var viaAge bytes.Buffer
	_, err = viaAge.ReadFrom(r)
	require.NoError(t, err)
	assert.Equal(t, plain, viaAge.Bytes())
}

func TestEncryptor_Encrypt_defaultWorkFactor(t *testing.T) {
	t.Parallel()
	e, err := New("key")
	require.NoError(t, err)
	var buf bytes.Buffer
	require.NoError(t, e.Encrypt(&buf, strings.NewReader("plan")))
	// The scrypt stanza is "-> scrypt <salt> <work factor>".
	header := strings.SplitN(buf.String(), "\n", 3)[1]
	assert.True(t, strings.HasSuffix(header, " 18"), header)
}

// limitedWriter fails once more than limit bytes are written, like a full disk.
type limitedWriter struct {
	limit int
	buf   bytes.Buffer
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.limit {
		return 0, syscall.ENOSPC
	}
	return w.buf.Write(p)
}

func TestEncryptor_Encrypt_writeError(t *testing.T) {
	t.Parallel()
	e := newTestEncryptor(t, "key")
	// Smaller than one chunk, so that the contents are written only when the encryption is closed.
	plain := bytes.Repeat([]byte("x"), 10_000)
	size := len(encrypt(t, e, plain))

	require.NoError(t, e.Encrypt(&limitedWriter{limit: size}, bytes.NewReader(plain)))
	require.ErrorIs(t, e.Encrypt(&limitedWriter{limit: size - 1}, bytes.NewReader(plain)), syscall.ENOSPC)
}

func TestEncryptor_Decrypt_errors(t *testing.T) {
	t.Parallel()
	e := newTestEncryptor(t, "key")
	encrypted := encrypt(t, e, []byte("plan data"))

	t.Run("another key", func(t *testing.T) {
		t.Parallel()
		other := newTestEncryptor(t, "another key")
		err := other.Decrypt(new(bytes.Buffer), bytes.NewReader(encrypted))
		require.ErrorIs(t, err, ErrWrongKey)
	})

	t.Run("not encrypted", func(t *testing.T) {
		t.Parallel()
		err := e.Decrypt(new(bytes.Buffer), strings.NewReader("plan data"))
		require.Error(t, err)
	})

	t.Run("changed after encryption", func(t *testing.T) {
		t.Parallel()
		changed := bytes.Clone(encrypted)
		changed[len(changed)-1] ^= 0x01
		var out bytes.Buffer
		require.Error(t, e.Decrypt(&out, bytes.NewReader(changed)))
		assert.Empty(t, out.Bytes())
	})

	t.Run("truncated", func(t *testing.T) {
		t.Parallel()
		require.Error(t, e.Decrypt(new(bytes.Buffer), bytes.NewReader(encrypted[:len(encrypted)-1])))
	})

	t.Run("work factor higher than the encryptor's", func(t *testing.T) {
		t.Parallel()
		costly, err := New("key", WithWorkFactor(testWorkFactor+1))
		require.NoError(t, err)
		err = e.Decrypt(new(bytes.Buffer), bytes.NewReader(encrypt(t, costly, []byte("plan data"))))
		require.ErrorContains(t, err, "work factor too large")
	})
}

func TestEncryptor_EncryptFileDecryptFile(t *testing.T) {
	t.Parallel()
	e := newTestEncryptor(t, "key")
	dir := t.TempDir()
	plainPath := filepath.Join(dir, "test.tfplan")
	encryptedPath := plainPath + Ext
	decryptedPath := filepath.Join(dir, "decrypted.tfplan")
	require.NoError(t, os.WriteFile(plainPath, []byte("plan data"), 0o600))

	require.NoError(t, e.EncryptFile(encryptedPath, plainPath))
	info, err := os.Stat(encryptedPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(filePerm), info.Mode().Perm())

	require.NoError(t, e.DecryptFile(decryptedPath, encryptedPath))
	decrypted, err := os.ReadFile(decryptedPath)
	require.NoError(t, err)
	assert.Equal(t, "plan data", string(decrypted))
	info, err = os.Stat(decryptedPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(filePerm), info.Mode().Perm())
}

func TestEncryptor_DecryptFile_errors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	encryptedPath := filepath.Join(dir, "test.tfplan"+Ext)
	require.NoError(t, os.WriteFile(encryptedPath, encrypt(t, newTestEncryptor(t, "key"), []byte("plan data")), 0o600))

	t.Run("another key leaves no file", func(t *testing.T) {
		t.Parallel()
		dst := filepath.Join(dir, "wrong-key.tfplan")
		err := newTestEncryptor(t, "another key").DecryptFile(dst, encryptedPath)
		require.ErrorIs(t, err, ErrWrongKey)
		assert.NoFileExists(t, dst)
	})

	t.Run("missing source leaves no file", func(t *testing.T) {
		t.Parallel()
		dst := filepath.Join(dir, "missing.tfplan")
		err := newTestEncryptor(t, "key").DecryptFile(dst, filepath.Join(dir, "missing"+Ext))
		require.ErrorIs(t, err, os.ErrNotExist)
		assert.NoFileExists(t, dst)
	})
}
