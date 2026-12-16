//go:build linux

package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNodeStateLockExcludesAnotherInstanceAndReleases(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	unlock, err := lockNodeState(dir)
	require.NoError(t, err)
	_, err = lockNodeState(dir)
	require.Error(t, err)
	unlock()
	unlock, err = lockNodeState(dir)
	require.NoError(t, err)
	unlock()
}

func TestNodeStateLockRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	require.NoError(t, os.Symlink(filepath.Join(dir, "foreign"), filepath.Join(dir, ".lock")))
	_, err := lockNodeState(dir)
	require.Error(t, err)
}

func TestNodeStateReadRejectsForeignFileForms(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state")
	require.NoError(t, os.WriteFile(path, []byte(`{}`), 0600))
	data, err := readNodeState(path)
	require.NoError(t, err)
	require.Equal(t, []byte(`{}`), data)
	require.NoError(t, os.Link(path, filepath.Join(dir, "alias")))
	_, err = readNodeState(path)
	require.Error(t, err)
	require.NoError(t, os.Remove(filepath.Join(dir, "alias")))
	require.NoError(t, os.Chmod(path, 0644))
	_, err = readNodeState(path)
	require.Error(t, err)
	require.NoError(t, os.Symlink(path, filepath.Join(dir, "symlink")))
	_, err = readNodeState(filepath.Join(dir, "symlink"))
	require.Error(t, err)
}
