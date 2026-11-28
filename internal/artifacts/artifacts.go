// Package artifacts stores files uploaded by users or attached by the agent.
//
// Every artifact lives at database/<agent>/artifacts/<token>, with the token
// as the only filename (no extension). Files can be several gigabytes large,
// so all data is streamed through io.Reader/io.Writer and never buffered as a
// whole in memory. Directory access goes through os.Root, which confines every
// operation to the agent's artifacts tree.
package artifacts

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/alex0esc/ceres/internal/constants"
)

// baseDir points at the database root. It is a variable so tests can redirect
// the store to a temporary directory without touching real agent data.
var baseDir = constants.DatabaseFolderPath

// NewToken returns an opaque, unguessable artifact token. The same token is
// used as the filename on disk, in download links and by file_download.
func NewToken() string {
	b := make([]byte, constants.ArtifactTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return constants.ArtifactTokenPrefix + "fallback"
	}
	return constants.ArtifactTokenPrefix + hex.EncodeToString(b)
}

// ValidToken checks the link-facing token format. Path safety does not depend
// on it (os.Root does that), but the download handler uses it to reject bad
// links with the same "invalid link" error as unknown tokens.
func ValidToken(token string) bool {
	prefix := constants.ArtifactTokenPrefix
	if !strings.HasPrefix(token, prefix) || len(token) != len(prefix)+2*constants.ArtifactTokenBytes {
		return false
	}
	for _, c := range token[len(prefix):] {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// rootFor opens the agent's artifacts directory as an os.Root. The agent name
// is resolved relative to the trusted database root, so os.Root/MkdirAll
// reject "..", absolute paths and escaping symlinks without any manual path
// parsing. create makes the directory when it does not exist yet.
func rootFor(agent string, create bool) (*os.Root, error) {
	if agent == "" || agent == "." || agent == ".." {
		return nil, fmt.Errorf("artifacts: invalid agent name %q", agent)
	}
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		return nil, fmt.Errorf("artifacts: failed to create database directory: %w", err)
	}
	base, err := os.OpenRoot(baseDir)
	if err != nil {
		return nil, fmt.Errorf("artifacts: failed to open database root: %w", err)
	}

	name := filepath.Join(agent, constants.ArtifactsFolderName)
	if create {
		if err := base.MkdirAll(name, 0o755); err != nil {
			base.Close()
			return nil, fmt.Errorf("artifacts: failed to create directory for %q: %w", agent, err)
		}
	}
	root, err := base.OpenRoot(name)
	base.Close()
	if err != nil {
		return nil, fmt.Errorf("artifacts: failed to open directory for %q: %w", agent, err)
	}
	return root, nil
}

// Store streams src into a new artifact. The token is generated here so a
// caller never has to invent one. The data is written to a temporary file in
// the same directory and renamed on success, so a partial file is never
// visible under its final token.
func Store(agent string, src io.Reader) (token string, size int64, err error) {
	root, err := rootFor(agent, true)
	if err != nil {
		return "", 0, err
	}
	defer root.Close()

	temp := "tmp-" + NewToken()
	f, err := root.Create(temp)
	if err != nil {
		return "", 0, fmt.Errorf("artifacts: failed to create temporary file for %q: %w", agent, err)
	}

	size, err = io.Copy(f, src)
	if err != nil {
		f.Close()
		root.Remove(temp)
		return "", 0, fmt.Errorf("artifacts: failed to write artifact for %q: %w", agent, err)
	}
	if err := f.Close(); err != nil {
		root.Remove(temp)
		return "", 0, fmt.Errorf("artifacts: failed to close artifact for %q: %w", agent, err)
	}

	token = NewToken()
	if err := root.Rename(temp, token); err != nil {
		root.Remove(temp)
		return "", 0, fmt.Errorf("artifacts: failed to store artifact for %q: %w", agent, err)
	}
	return token, size, nil
}

// Open returns a handle to an artifact. The caller must close it. A missing
// file is reported as os.ErrNotExist so callers can map it to "invalid link".
func Open(agent, token string) (*os.File, error) {
	root, err := rootFor(agent, false)
	if err != nil {
		return nil, err
	}
	f, err := root.Open(token)
	root.Close()
	if err != nil {
		return nil, fmt.Errorf("artifacts: failed to open %q for %q: %w", token, agent, err)
	}
	return f, nil
}

// Delete removes one artifact. A missing file is not an error.
func Delete(agent, token string) error {
	root, err := rootFor(agent, true)
	if err != nil {
		return err
	}
	defer root.Close()

	if err := root.Remove(token); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("artifacts: failed to delete %q for %q: %w", token, agent, err)
	}
	return nil
}

// DeleteAll removes every artifact of an agent. It is used when the chat is
// cleared or compressed, since no download link remains visible in the chat.
func DeleteAll(agent string) error {
	root, err := rootFor(agent, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()

	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return fmt.Errorf("artifacts: failed to list directory for %q: %w", agent, err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if err := root.Remove(entry.Name()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("artifacts: failed to delete %q for %q: %w", entry.Name(), agent, err)
		}
	}
	return nil
}
