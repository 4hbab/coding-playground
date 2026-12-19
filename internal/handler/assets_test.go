package handler

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAssets(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		path := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	version := func() string {
		a, err := NewAssets(dir)
		require.NoError(t, err)
		return a.Version()
	}

	write("js/app.js", "v1")
	write("css/style.css", "body{}")
	first := version()
	assert.Regexp(t, regexp.MustCompile(`^[0-9a-f]{10}$`), first)
	assert.Equal(t, first, version(), "same files, same version")

	write("js/app.js", "v2")
	changed := version()
	assert.NotEqual(t, first, changed, "editing a file changes the version")

	require.NoError(t, os.Rename(filepath.Join(dir, "js/app.js"), filepath.Join(dir, "js/main.js")))
	assert.NotEqual(t, changed, version(), "renaming a file changes the version")

	a, err := NewAssets(dir)
	require.NoError(t, err)
	assert.Equal(t, "/static/js/app.js?v="+a.Version(), a.URL("js/app.js"))
	assert.Equal(t, "/static/js/app.js?v="+a.Version(), a.URL("/js/app.js"))

	_, err = NewAssets(filepath.Join(dir, "missing"))
	assert.Error(t, err)
}
