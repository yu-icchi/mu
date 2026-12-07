package archive

import (
	"archive/zip"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnzip(t *testing.T) {
	t.Parallel()
	dest := t.TempDir()
	src := "./testdata/mu_aws.zip"
	archiver := NewZipArchiver()
	err := archiver.Decompress(dest, src)
	require.NoError(t, err)
	info, err := os.Stat(dest + "/aws.tfplan")
	require.NoError(t, err)
	assert.Equal(t, "aws.tfplan", info.Name())
	assert.False(t, info.IsDir())
}

// A project whose dir is "." (repository root) decompresses its plan file into ".".
func TestUnzip_CurrentDir(t *testing.T) {
	src, err := filepath.Abs("./testdata/mu_aws.zip")
	require.NoError(t, err)
	t.Chdir(t.TempDir())

	archiver := NewZipArchiver()
	err = archiver.Decompress(".", src)
	require.NoError(t, err)
	info, err := os.Stat("aws.tfplan")
	require.NoError(t, err)
	assert.False(t, info.IsDir())
}

func TestUnzip_IllegalFilePath(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"parent directory": "../evil.tfplan",
		"nested parent":    "sub/../../evil.tfplan",
		"absolute path":    "/evil.tfplan",
	}
	for name, entry := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			src := filepath.Join(root, "evil.zip")
			writeZip(t, src, zipEntry{name: entry, mode: 0o644})
			dest := filepath.Join(root, "dest")
			require.NoError(t, os.Mkdir(dest, 0o755))

			archiver := NewZipArchiver()
			err := archiver.Decompress(dest, src)
			require.ErrorIs(t, err, errIllegalFilePath)
			_, err = os.Stat(filepath.Join(root, "evil.tfplan"))
			assert.ErrorIs(t, err, os.ErrNotExist)
		})
	}
}

// Directories must be traversable even when the archive gives them (or only their files)
// a mode without the execute bit.
func TestUnzip_DirectoryMode(t *testing.T) {
	t.Parallel()
	tests := map[string][]zipEntry{
		"no directory entry": {
			{name: "sub/aws.tfplan", mode: 0o644},
		},
		"directory entry with file mode": {
			{name: "sub/", mode: fs.ModeDir | 0o644},
			{name: "sub/aws.tfplan", mode: 0o644},
		},
	}
	for name, entries := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			src := filepath.Join(root, "sub.zip")
			writeZip(t, src, entries...)
			dest := filepath.Join(root, "dest")
			require.NoError(t, os.Mkdir(dest, 0o755))

			archiver := NewZipArchiver()
			err := archiver.Decompress(dest, src)
			require.NoError(t, err)
			data, err := os.ReadFile(filepath.Join(dest, "sub", "aws.tfplan"))
			require.NoError(t, err)
			assert.Equal(t, "plan data", string(data))
		})
	}
}

type zipEntry struct {
	name string
	mode fs.FileMode
}

func writeZip(t *testing.T, path string, entries ...zipEntry) {
	t.Helper()
	f, err := os.Create(path)
	require.NoError(t, err)
	defer func() {
		require.NoError(t, f.Close())
	}()
	w := zip.NewWriter(f)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		h.SetMode(e.mode)
		fw, err := w.CreateHeader(h)
		require.NoError(t, err)
		if !e.mode.IsDir() {
			_, err = fw.Write([]byte("plan data"))
			require.NoError(t, err)
		}
	}
	require.NoError(t, w.Close())
}
