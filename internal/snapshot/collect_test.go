package snapshot

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/neox5/snp/internal/config"
)

// starterGitignore is the .gitignore of the ssh-public-keys-starter repository.
const starterGitignore = `# Block everything
*

# Allow only specific directories
!automation/
!personal/
!emergency/

# Allow only specific files
!automation/*.pub
!personal/*.pub
!emergency/*.pub

# Allow placeholders that keep empty directories tracked
!.gitkeep

# Allow documentation
!README.md
!.gitignore
`

// TestCollect_StarterRepo is the original bug: the allowlist .gitignore of the
// starter repository produced an empty snapshot.
func TestCollect_StarterRepo(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		".gitignore":                        starterGitignore,
		"README.md":                         "readme",
		"automation/.gitkeep":               "",
		"automation/id_ed25519_ansible":     "PRIVATE",
		"automation/id_ed25519_ansible.pub": "ssh-ed25519 AAA ansible",
		"personal/.gitkeep":                 "",
		"personal/id_ed25519_laptop":        "PRIVATE",
		"emergency/.gitkeep":                "",
		"sub/.gitkeep":                      "",
		"sub/x":                             "x",
	}
	for name, content := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	entries, err := collect(&config.Config{SourceDir: root, Depth: -1}, root)
	if err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, e := range entries {
		got = append(got, e.RelPath)
	}
	sort.Strings(got)

	// same as: git ls-files --others --exclude-standard
	want := []string{
		".gitignore",
		"README.md",
		"automation/.gitkeep",
		"automation/id_ed25519_ansible.pub",
		"emergency/.gitkeep",
		"personal/.gitkeep",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("collected %v, want %v", got, want)
	}
}

// symlinkTree builds a tree with a directory symlink, a file symlink and a
// broken symlink. It skips the test where symlinks cannot be created.
func symlinkTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()

	for _, dir := range []string{"shared", "lab"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "shared", "a.yaml"), []byte("a: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	links := map[string]string{
		"lab/group_vars": "../shared",
		"lab/a.yaml":     "../shared/a.yaml",
		"lab/broken":     "missing",
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Skipf("symlinks not supported: %v", err)
		}
	}
	return root
}

// Symlinks are collected as entries of their own and never followed.
func TestCollect_Symlinks(t *testing.T) {
	root := symlinkTree(t)

	entries, err := collect(&config.Config{SourceDir: root, Depth: -1}, root)
	if err != nil {
		t.Fatal(err)
	}

	byPath := map[string]*Entry{}
	for _, e := range entries {
		byPath[e.RelPath] = e
	}

	wantLinks := map[string]string{
		"lab/group_vars": "../shared",
		"lab/a.yaml":     "../shared/a.yaml",
		"lab/broken":     "missing",
	}
	for p, target := range wantLinks {
		e, ok := byPath[p]
		if !ok {
			t.Errorf("%s not collected", p)
			continue
		}
		if !e.IsSymlink || e.IsDir || e.Target != target {
			t.Errorf("%s = {IsSymlink:%v IsDir:%v Target:%q}, want symlink to %q", p, e.IsSymlink, e.IsDir, e.Target, target)
		}
	}

	if e := byPath["shared/a.yaml"]; e == nil || e.IsSymlink {
		t.Errorf("shared/a.yaml = %+v, want regular file", e)
	}
	for p := range byPath {
		if strings.HasPrefix(p, "lab/group_vars/") {
			t.Errorf("followed directory symlink: %s", p)
		}
	}
}

// A symlink is shown in the index with its target and in the content as one
// target line; Build does not fail on directory or broken links.
func TestBuild_Symlinks(t *testing.T) {
	root := symlinkTree(t)

	s := New(&config.Config{SourceDir: root, Depth: -1, NoGitLog: true})
	if err := s.Collect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.Build(); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if _, err := s.WriteTo(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()

	indexLine := regexp.MustCompile(`(?m)^lab/group_vars \[(\d+)-(\d+)\] \(symlink -> \.\./shared\)$`)
	m := indexLine.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("index line for lab/group_vars missing:\n%s", out)
	}
	if m[1] != m[2] {
		t.Errorf("line range %s-%s, want a single line", m[1], m[2])
	}
	if !strings.Contains(out, "# lab/group_vars\n-> ../shared\n") {
		t.Errorf("content section for lab/group_vars missing:\n%s", out)
	}
	if !strings.Contains(out, "# lab/broken\n-> missing\n") {
		t.Errorf("content section for lab/broken missing:\n%s", out)
	}
}
