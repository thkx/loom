// Package pathguard resolves workspace-relative paths without allowing lexical
// traversal or existing symlinks to escape the configured workspace.
package pathguard

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Resolve is a legacy check-then-use helper retained for compatibility only.
// It is not a race-resistant security boundary: callers must not use its returned
// pathname for security-sensitive I/O. Prefer CleanRelative followed by an actual
// operation through an opened os.Root, which anchors path resolution to the root.
func Resolve(root, relPath string) (string, error) {
	if filepath.IsAbs(relPath) {
		return "", fmt.Errorf("path 不能是绝对路径: %s", relPath)
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolve workspace root: %w", err)
	}
	full := filepath.Clean(filepath.Join(rootAbs, relPath))
	if !within(rootAbs, full) {
		return "", fmt.Errorf("path 跳出了工作目录范围: %s", relPath)
	}
	resolvedRoot, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return "", fmt.Errorf("resolve workspace root symlinks: %w", err)
	}

	probe := full
	var suffix []string
	for {
		if _, err := os.Lstat(probe); err == nil {
			resolved, err := filepath.EvalSymlinks(probe)
			if err != nil {
				return "", fmt.Errorf("resolve workspace path symlinks: %w", err)
			}
			candidate := resolved
			for i := len(suffix) - 1; i >= 0; i-- {
				candidate = filepath.Join(candidate, suffix[i])
			}
			if !within(resolvedRoot, candidate) {
				return "", fmt.Errorf("path 跳出了工作目录范围（符号链接）: %s", relPath)
			}
			return full, nil
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("inspect workspace path: %w", err)
		}

		parent := filepath.Dir(probe)
		if parent == probe {
			return "", fmt.Errorf("无法解析工作目录路径: %s", relPath)
		}
		suffix = append(suffix, filepath.Base(probe))
		probe = parent
	}
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}

// CleanRelative validates only the lexical form of a workspace-relative name.
// It is not filesystem confinement by itself: callers must perform the actual
// operation through an opened os.Root. Root-relative operations anchor resolution
// and prevent symlink traversal outside that root even if path components race.
// os.Root does not prevent escape through mount points or bind mounts; deployment
// mount topology remains part of the workspace trust boundary.
// The empty string and dot refer to the workspace root (for directory listing).
func CleanRelative(relPath string) (string, error) {
	if relPath == "" || relPath == "." {
		return ".", nil
	}
	if filepath.IsAbs(relPath) || filepath.VolumeName(relPath) != "" {
		return "", fmt.Errorf("path 不能是绝对路径: %s", relPath)
	}
	clean := filepath.Clean(relPath)
	if !filepath.IsLocal(clean) {
		return "", fmt.Errorf("path 跳出了工作目录范围: %s", relPath)
	}
	return clean, nil
}

// OpenVerifiedRoot opens a real directory and verifies that the opened root is
// the same directory observed at the final path component before the open.
// This rejects a symlinked or replaced workspace-root entry. It does not make
// ancestor components immutable and does not prevent mount/bind-mount traversal.
func OpenVerifiedRoot(path string) (*os.Root, error) {
	// Clean first: a trailing separator can make Lstat follow a final symlink.
	path = filepath.Clean(path)
	pathInfo, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("inspect workspace root: %w", err)
	}
	if !pathInfo.IsDir() || pathInfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("workspace root must be a real directory, not a symlink")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, fmt.Errorf("open workspace root: %w", err)
	}
	openedInfo, err := root.Stat(".")
	if err != nil {
		_ = root.Close()
		return nil, fmt.Errorf("stat opened workspace root: %w", err)
	}
	if !os.SameFile(pathInfo, openedInfo) {
		_ = root.Close()
		return nil, fmt.Errorf("workspace root changed while it was being opened")
	}
	return root, nil
}
