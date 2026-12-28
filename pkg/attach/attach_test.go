package attach

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

func TestLoadReadsAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.pdf")
	require.NoError(t, os.WriteFile(path, []byte("%PDF-1.7"), 0o600))

	attachment, err := Load("  " + path + " ")
	require.NoError(t, err)
	assert.Equal(t, "report.pdf", attachment.Filename)
	assert.Equal(t, "application/pdf", attachment.MimeType)
	assert.Equal(t, int64(8), attachment.Size)
	assert.Equal(t, []byte("%PDF-1.7"), attachment.Data)
}

func TestLoadRefusesWhatCannotBeSent(t *testing.T) {
	dir := t.TempDir()
	_, err := Load(dir)
	require.ErrorContains(t, err, "is a directory")

	_, err = Load(filepath.Join(dir, "missing.txt"))
	require.ErrorContains(t, err, "read attachment")

	big := filepath.Join(dir, "big.bin")
	file, err := os.Create(big)
	require.NoError(t, err)
	require.NoError(t, file.Truncate(models.MaxAttachmentBytes+1))
	require.NoError(t, file.Close())
	_, err = Load(big)
	require.ErrorContains(t, err, "more than mail servers take")
}

func TestExpandHome(t *testing.T) {
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	got, err := ExpandHome("~/Documents/a.txt")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, "Documents/a.txt"), got)
	got, err = ExpandHome("/tmp/~x")
	require.NoError(t, err)
	assert.Equal(t, "/tmp/~x", got)
}

func TestHumanSize(t *testing.T) {
	assert.Equal(t, "512 B", HumanSize(512))
	assert.Equal(t, "14 KB", HumanSize(14<<10))
	assert.Equal(t, "3.5 MB", HumanSize(3<<20+1<<19))
}
