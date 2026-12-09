package sandbox

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPathJail_ValidPaths(t *testing.T) {
	root := t.TempDir()
	jail, err := NewPathJail(root)
	if err != nil {
		t.Fatalf("NewPathJail failed: %v", err)
	}

	cases := []struct {
		in      string
		wantRel string
	}{
		{"", ""},
		{".", ""},
		{"notes/go.md", "notes/go.md"},
		{`notes\sub\test.md`, "notes/sub/test.md"},
		{"a/b/../c.md", "a/c.md"},
	}

	for _, tc := range cases {
		rp, err := jail.Resolve(tc.in)
		if err != nil {
			t.Errorf("Resolve(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if rp.RelPath != tc.wantRel {
			t.Errorf("Resolve(%q) rel = %q, want %q", tc.in, rp.RelPath, tc.wantRel)
		}
	}
}

func TestPathJail_BlocksEscapesAndForbidden(t *testing.T) {
	root := t.TempDir()
	jail, err := NewPathJail(root)
	if err != nil {
		t.Fatalf("NewPathJail failed: %v", err)
	}

	escapeCases := []string{
		"..",
		"../secret.md",
		"notes/../../secret.md",
		"/etc/passwd",
		`C:\Windows\System32\cmd.exe`,
		`\\server\share\file.md`,
		"C:relative.md",
	}
	for _, c := range escapeCases {
		if _, err := jail.Resolve(c); !errors.Is(err, ErrPathEscape) {
			t.Errorf("Resolve(%q) expected ErrPathEscape, got %v", c, err)
		}
	}

	forbiddenCases := []string{
		".git/config",
		"sub/.git/HEAD",
		".pagent/pagent.db",
		".env",
	}
	for _, c := range forbiddenCases {
		if _, err := jail.Resolve(c); !errors.Is(err, ErrForbiddenPath) {
			t.Errorf("Resolve(%q) expected ErrForbiddenPath, got %v", c, err)
		}
	}
}

func TestPathJail_ResolveMarkdown(t *testing.T) {
	root := t.TempDir()
	jail, err := NewPathJail(root)
	if err != nil {
		t.Fatalf("NewPathJail failed: %v", err)
	}

	if _, err := jail.ResolveMarkdown("notes/doc.md"); err != nil {
		t.Errorf("expected .md to pass, got %v", err)
	}
	if _, err := jail.ResolveMarkdown("script.exe"); !errors.Is(err, ErrInvalidPath) {
		t.Errorf("expected .exe to fail with ErrInvalidPath, got %v", err)
	}
	if _, err := jail.ResolveMarkdown("."); !errors.Is(err, ErrInvalidPath) {
		t.Errorf("expected root dir to fail with ErrInvalidPath, got %v", err)
	}
}

func TestPathJail_SymlinkEscape(t *testing.T) {
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.md")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	linkPath := filepath.Join(root, "escape.md")
	if err := os.Symlink(outsideFile, linkPath); err != nil {
		// On Windows without Developer Mode / admin privileges, symlink creation may fail.
		t.Skipf("symlink creation unavailable in this environment: %v", err)
	}

	jail, err := NewPathJail(root)
	if err != nil {
		t.Fatalf("NewPathJail failed: %v", err)
	}

	if _, err := jail.Resolve("escape.md"); !errors.Is(err, ErrSymlinkEscape) {
		t.Errorf("expected ErrSymlinkEscape, got %v", err)
	}
}
