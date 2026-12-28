// Package attach reads files from disk as message attachments. It is apart from
// pkg/compose, which services import and which does no I/O.
package attach

import (
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/core/models"
)

// Load reads the file at path as an attachment: its base name, its
// MIME type by extension and its data. A leading ~ is the home directory.
func Load(path string) (*models.Attachment, error) {
	path, err := ExpandHome(strings.TrimSpace(path))
	if err != nil {
		return nil, err
	}
	if path == "" {
		return nil, errors.New("no file given")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, errors.Wrapf(err, "read attachment %s", path)
	}
	if info.IsDir() {
		return nil, errors.Errorf("%s is a directory", path)
	}
	if info.Size() > models.MaxAttachmentBytes {
		return nil, errors.Errorf("%s is %s, more than mail servers take (%s)",
			filepath.Base(path), HumanSize(info.Size()), HumanSize(models.MaxAttachmentBytes))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.Wrapf(err, "read attachment %s", path)
	}
	filename := filepath.Base(path)
	mimeType := mime.TypeByExtension(strings.ToLower(filepath.Ext(filename)))
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	return &models.Attachment{Filename: filename, Size: int64(len(data)), MimeType: mimeType, Data: data}, nil
}

// ExpandHome turns a leading ~ (or ~/…) into the home directory.
func ExpandHome(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.Wrap(err, "find the home directory")
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~")), nil
}

// HumanSize is a byte count as people read it: 512 B, 14 KB, 3.2 MB.
func HumanSize(bytes int64) string {
	switch {
	case bytes >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(bytes)/(1<<20))
	case bytes >= 1<<10:
		return fmt.Sprintf("%d KB", bytes>>10)
	}
	return fmt.Sprintf("%d B", bytes)
}
