package handler

// ASSET VERSIONS (cache busting)
//
// Pages link to static files with a version in the URL:
//
//	{{asset "js/app.js"}} → /static/js/app.js?v=3f9a1c2b7d
//
// The version is a hash of every file under the static directory, computed once
// at startup. When any file changes, every URL changes, so a browser can never
// combine a new page with JavaScript it cached from an older deploy, not even
// a copy it cached before the files were sent with Cache-Control: no-cache.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"os"
	"strings"
)

// Assets builds versioned URLs for static files.
type Assets struct {
	version string
}

// NewAssets hashes the files under staticDir (paths and contents). It reads
// through an fs.FS rooted at staticDir, so it can't reach outside it.
func NewAssets(staticDir string) (*Assets, error) {
	root := os.DirFS(staticDir)
	h := sha256.New()
	err := fs.WalkDir(root, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		// The path is part of the hash too, so renaming a file changes the version.
		_, _ = fmt.Fprintf(h, "%s\x00", path)
		f, err := root.Open(path)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		_, err = io.Copy(h, f)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("hashing static files: %w", err)
	}
	return &Assets{version: hex.EncodeToString(h.Sum(nil))[:10]}, nil
}

// Version is the current hash, e.g. "3f9a1c2b7d".
func (a *Assets) Version() string { return a.version }

// URL returns the versioned URL of a file under /static/.
func (a *Assets) URL(path string) string {
	return "/static/" + strings.TrimPrefix(path, "/") + "?v=" + a.version
}

// FuncMap gives templates {{asset "js/app.js"}}.
func (a *Assets) FuncMap() template.FuncMap {
	return template.FuncMap{"asset": a.URL}
}
