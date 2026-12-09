package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var (
	ErrPathEscape     = errors.New("path escapes workspace root")
	ErrForbiddenPath  = errors.New("access to protected internal path is forbidden")
	ErrInvalidPath    = errors.New("invalid relative path")
	ErrSymlinkEscape  = errors.New("symlink target escapes workspace root")
)

// PathJail enforces strict workspace filesystem confinement.
// All file reads and staged mutations must pass through PathJail.
type PathJail struct {
	rootAbs      string
	rootResolved string
}

// NewPathJail validates that rootDir exists and is a directory, resolving symlinks on the root itself.
func NewPathJail(rootDir string) (*PathJail, error) {
	if strings.TrimSpace(rootDir) == "" {
		return nil, fmt.Errorf("%w: empty root directory", ErrInvalidPath)
	}
	abs, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace root: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("stat workspace root: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("workspace root is not a directory: %s", abs)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("eval symlinks on root: %w", err)
	}
	return &PathJail{
		rootAbs:      filepath.Clean(abs),
		rootResolved: filepath.Clean(resolved),
	}, nil
}

func (j *PathJail) Root() string {
	return j.rootResolved
}

// ResolvedPath holds both the safe absolute path on disk and its canonical POSIX relative path.
type ResolvedPath struct {
	AbsPath string
	RelPath string // slash-separated, e.g. "tech/go/concurrency.md" or "" for root
}

// Resolve validates a workspace-relative path and guarantees it stays inside the root directory,
// including checking symlinks on existing paths or their nearest existing parent directories.
func (j *PathJail) Resolve(relPath string) (ResolvedPath, error) {
	if strings.ContainsRune(relPath, '\x00') {
		return ResolvedPath{}, fmt.Errorf("%w: null byte in path", ErrInvalidPath)
	}

	raw := strings.TrimSpace(relPath)
	if raw == "" || raw == "." || raw == "/" || raw == "\\" {
		return ResolvedPath{
			AbsPath: j.rootResolved,
			RelPath: "",
		}, nil
	}

	// Reject explicit absolute paths (both POSIX "/" and Windows "\"), volume prefixes (e.g. C:\ or C:foo), and UNC paths.
	if filepath.IsAbs(raw) || filepath.VolumeName(raw) != "" || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) {
		return ResolvedPath{}, fmt.Errorf("%w: absolute or volume path not allowed (%s)", ErrPathEscape, relPath)
	}

	// Normalize separators and clean relative path.
	normalized := strings.ReplaceAll(raw, `\`, "/")
	cleaned := filepath.Clean(filepath.FromSlash(normalized))
	if cleaned == "." {
		return ResolvedPath{
			AbsPath: j.rootResolved,
			RelPath: "",
		}, nil
	}

	// Reject upward traversal.
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return ResolvedPath{}, fmt.Errorf("%w: %s", ErrPathEscape, relPath)
	}

	// Reject protected internal directories like .git or .pagent.
	if isForbiddenRel(cleaned) {
		return ResolvedPath{}, fmt.Errorf("%w: %s", ErrForbiddenPath, relPath)
	}

	candidate := filepath.Join(j.rootResolved, cleaned)
	if !isWithinRoot(j.rootResolved, candidate) {
		return ResolvedPath{}, fmt.Errorf("%w: %s", ErrPathEscape, relPath)
	}

	// Symlink escape guard: walk up until an existing path is found and verify its resolved target.
	if err := j.verifySymlinkChain(candidate); err != nil {
		return ResolvedPath{}, err
	}

	relCanonical, err := filepath.Rel(j.rootResolved, candidate)
	if err != nil {
		return ResolvedPath{}, fmt.Errorf("compute relative path: %w", err)
	}
	if relCanonical == "." {
		relCanonical = ""
	}
	return ResolvedPath{
		AbsPath: candidate,
		RelPath: filepath.ToSlash(relCanonical),
	}, nil
}

// ResolveMarkdown resolves a path and ensures it targets a Markdown file (.md or .markdown).
func (j *PathJail) ResolveMarkdown(relPath string) (ResolvedPath, error) {
	rp, err := j.Resolve(relPath)
	if err != nil {
		return ResolvedPath{}, err
	}
	if rp.RelPath == "" {
		return ResolvedPath{}, fmt.Errorf("%w: expected a markdown file, got workspace root", ErrInvalidPath)
	}
	ext := strings.ToLower(filepath.Ext(rp.RelPath))
	if ext != ".md" && ext != ".markdown" {
		return ResolvedPath{}, fmt.Errorf("%w: only .md/.markdown files are allowed (%s)", ErrInvalidPath, relPath)
	}
	return rp, nil
}

func (j *PathJail) verifySymlinkChain(candidate string) error {
	curr := candidate
	for {
		_, err := os.Lstat(curr)
		if err == nil {
			resolved, evalErr := filepath.EvalSymlinks(curr)
			if evalErr != nil {
				return fmt.Errorf("%w: cannot resolve symlink %s: %v", ErrSymlinkEscape, curr, evalErr)
			}
			if !isWithinRoot(j.rootResolved, filepath.Clean(resolved)) {
				return fmt.Errorf("%w: %s -> %s", ErrSymlinkEscape, curr, resolved)
			}
			return nil
		}
		if !os.IsNotExist(err) {
			return fmt.Errorf("stat path %s: %w", curr, err)
		}
		parent := filepath.Dir(curr)
		if parent == curr {
			return fmt.Errorf("%w: reached filesystem root", ErrPathEscape)
		}
		curr = parent
		if !isWithinRoot(j.rootResolved, curr) {
			return fmt.Errorf("%w: parent outside root", ErrPathEscape)
		}
	}
}

func isWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func isForbiddenRel(cleaned string) bool {
	parts := strings.Split(filepath.ToSlash(cleaned), "/")
	for _, p := range parts {
		lower := strings.ToLower(p)
		if lower == ".git" || lower == ".pagent" || lower == ".env" {
			return true
		}
	}
	return false
}
