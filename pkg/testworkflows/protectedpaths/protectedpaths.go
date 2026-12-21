package protectedpaths

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// PullSecretsPath is where the processor mounts the pull secrets in the containers with the service account token.
const PullSecretsPath = "/.tktw-pull-secrets"

// Secret are the paths that Testkube never reads on behalf of a workflow.
var Secret = []string{"/var/run/secrets", "/run/secrets", PullSecretsPath, "/proc", "/sys"}

// System are the paths of the toolkit image and the secret paths, which a workflow may not cover, read from or write
// to through Testkube in a container with the service account token.
var System = append([]string{"/toolkit", "/init", "/.tktw-bin", "/etc", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/dev"}, Secret...)

// Inside reports whether p is one of the paths or under one of them.
func Inside(p string, paths []string) bool {
	p = path.Clean("/" + p)
	return slices.ContainsFunc(paths, func(sp string) bool { return p == sp || strings.HasPrefix(p, sp+"/") })
}

// Overlaps reports whether p is one of the paths, under one of them, or above one of them (so "/" overlaps all).
func Overlaps(p string, paths []string) bool {
	p = path.Clean("/" + p)
	return Inside(p, paths) || slices.ContainsFunc(paths, func(sp string) bool { return p == "/" || strings.HasPrefix(sp, p+"/") })
}

// maxSymlinks bounds how many symlinks Resolve follows, as the kernel does.
const maxSymlinks = 40

// Resolve returns p with its symlinks resolved, also when the target does not exist (a dangling link to a secret path
// is still a link to it).
func Resolve(p string) string {
	return resolve(path.Clean("/"+p), maxSymlinks, func(string) {})
}

// resolve follows the symlinks of p and calls visit with p and every path on the way, so a check sees each hop and
// not only where the chain ends.
func resolve(p string, budget int, visit func(string)) string {
	visit(p)
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		visit(filepath.ToSlash(resolved))
		return filepath.ToSlash(resolved)
	}
	if p == "/" || budget == 0 {
		return p
	}
	dir, base := path.Split(p)
	parent := resolve(path.Clean(dir), budget-1, visit)
	joined := path.Join(parent, base)
	visit(joined)
	target, err := os.Readlink(joined)
	if err != nil {
		return joined
	}
	if !path.IsAbs(target) {
		target = path.Join(parent, target)
	}
	return resolve(path.Clean(target), budget-1, visit)
}

// hopInside reports whether p, or a path its symlinks lead through, is one of the paths or under one of them.
func hopInside(p string, paths []string) bool {
	inside := false
	resolve(path.Clean("/"+p), maxSymlinks, func(hop string) {
		inside = inside || Inside(hop, paths)
	})
	return inside
}

// Refused reports whether Testkube may not read p on behalf of a workflow: p, or a path its symlinks lead through,
// is a secret path.
func Refused(p string) bool {
	return hopInside(p, Secret)
}

// OverlapsSystem reports whether p, or what it resolves to, overlaps a system path.
func OverlapsSystem(p string) bool {
	return Overlaps(p, System) || Overlaps(Resolve(p), System) || hopInside(p, System)
}

type rootFS struct {
	base fs.FS
}

// RootFS is os.DirFS("/") without the secret paths: opening one, directly or through a symlink, fails with
// fs.ErrPermission. Listing "/" still shows their names.
func RootFS() fs.FS {
	return rootFS{base: os.DirFS("/")}
}

// NewFS restricts a filesystem rooted at "/" in the same way as RootFS, for tests.
func NewFS(base fs.FS) fs.FS {
	return rootFS{base: base}
}

func (r rootFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if Refused("/" + name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrPermission}
	}
	return r.base.Open(name)
}
