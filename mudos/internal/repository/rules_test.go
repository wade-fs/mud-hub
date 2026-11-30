package repository

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const goodManifest = `{"manifest_version":1,"world_id":"upstream","version":"1.0.0","name":"U","requires":{"driver_api":1}}`

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		full := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "-c", "protocol.file.allow=always"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commitAll(t *testing.T, repo, message string) string {
	t.Helper()
	run(t, repo, "add", "-A", "-f")
	run(t, repo, "commit", "-q", "--allow-empty", "-m", message)
	return run(t, repo, "rev-parse", "HEAD")
}

func newRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := t.TempDir()
	run(t, repo, "init", "-q", "-b", "main")
	writeFiles(t, repo, files)
	commitAll(t, repo, "initial")
	return repo
}

func fetchAndCheck(t *testing.T, repo, ref, subdir string, limits Limits) (*snapshot, error) {
	t.Helper()
	s, err := fetch(context.Background(), repo, ref, subdir, t.TempDir())
	if err != nil {
		return nil, err
	}
	return s, checkEntries(s.entries, limits)
}

func TestSourceAddresses(t *testing.T) {
	local := t.TempDir()
	for _, ok := range []string{"https://example.com/a/b.git", "ssh://git@example.com/a.git", "git@example.com:a/b.git", "file:///srv/repo", local} {
		if _, err := normalizeSource(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", "-oProxyCommand=x", "--upload-pack=touch /tmp/x", "http://example.com/a.git", "git://example.com/a", "ext::sh -c id", "https://user:pw@example.com/a",
		"https://token@example.com/a", "ssh://git:pw@example.com/a", "https://example.com/a?token=x", "ftp://example.com/a", "/no/such/directory",
	} {
		if got, err := normalizeSource(bad); err == nil {
			t.Errorf("%q accepted as %q", bad, got)
		}
	}
}

func TestRepositoryRules(t *testing.T) {
	cases := map[string]struct {
		prepare func(t *testing.T, repo string)
		want    string
	}{
		"symlink": {func(t *testing.T, repo string) {
			if err := os.Symlink("../../etc/passwd", filepath.Join(repo, "leak")); err != nil {
				t.Fatal(err)
			}
		}, "符號連結"},
		"link inside the repo": {func(t *testing.T, repo string) {
			if err := os.Symlink("manifest.json", filepath.Join(repo, "alias")); err != nil {
				t.Fatal(err)
			}
		}, "符號連結"},
		"submodule": {func(t *testing.T, repo string) {
			other := newRepo(t, map[string]string{"x": "1"})
			run(t, repo, "submodule", "add", "-q", other, "sub")
		}, "子模組"},
		"player save":  {func(t *testing.T, repo string) { writeFiles(t, repo, map[string]string{"data/user/admin.o": "{}"}) }, "運行資料"},
		"world state":  {func(t *testing.T, repo string) { writeFiles(t, repo, map[string]string{"data/state.o": "{}"}) }, "運行資料"},
		"log":          {func(t *testing.T, repo string) { writeFiles(t, repo, map[string]string{"log/debug.txt": "x"}) }, "運行資料"},
		"control char": {func(t *testing.T, repo string) { writeFiles(t, repo, map[string]string{"a\nb": "x"}) }, "不允許的字元"},
		"large file": {func(t *testing.T, repo string) {
			writeFiles(t, repo, map[string]string{"big": strings.Repeat("x", 2000)})
		}, "單檔上限"},
		"total": {func(t *testing.T, repo string) {
			writeFiles(t, repo, map[string]string{"a": strings.Repeat("x", 900), "b": strings.Repeat("x", 900), "c": strings.Repeat("x", 900)})
		}, "總大小"},
		"too many": {func(t *testing.T, repo string) {
			for i := 0; i < 12; i++ {
				writeFiles(t, repo, map[string]string{"f" + strings.Repeat("i", i+1): "x"})
			}
		}, "檔案數"},
	}
	limits := Limits{Files: 8, FileBytes: 1000, TotalBytes: 2000}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			repo := newRepo(t, map[string]string{"manifest.json": goodManifest})
			c.prepare(t, repo)
			commitAll(t, repo, name)
			_, err := fetchAndCheck(t, repo, "main", "", limits)
			if !errors.Is(err, ErrRules) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}

func TestExtractExactContent(t *testing.T) {
	repo := newRepo(t, map[string]string{
		"worlds/a/manifest.json": goodManifest, "worlds/a/rooms/r.c": "room", "worlds/a/empty": "", "worlds/a/bin.dat": "\x00\x01\n\n",
		"worlds/a/data/.gitkeep": "", "worlds/a/data/defs/x.json": "{}", "outside.txt": "not part of the world",
		// 匯出與過濾屬性不得影響取出的內容
		".gitattributes": "worlds/a/rooms/r.c export-ignore\n*.dat text eol=crlf filter=nope\n",
	})
	first := run(t, repo, "rev-parse", "HEAD")
	run(t, repo, "tag", "v1")
	writeFiles(t, repo, map[string]string{"worlds/a/rooms/r.c": "changed"})
	commitAll(t, repo, "second")

	for _, ref := range []string{"v1", first, first[:10]} {
		s, err := fetchAndCheck(t, repo, ref, "worlds/a", DefaultLimits)
		if err != nil {
			t.Fatal(err)
		}
		if s.commit != first {
			t.Fatalf("%s resolved to %s", ref, s.commit)
		}
		dest := filepath.Join(t.TempDir(), "out")
		if err := s.extract(context.Background(), dest); err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]string{"rooms/r.c": "room", "empty": "", "bin.dat": "\x00\x01\n\n", "data/defs/x.json": "{}"} {
			if got, err := os.ReadFile(filepath.Join(dest, name)); err != nil || string(got) != want {
				t.Errorf("%s = %q %v", name, got, err)
			}
		}
		if _, err := os.Stat(filepath.Join(dest, "outside.txt")); err == nil {
			t.Error("file outside the subdirectory extracted")
		}
		if _, err := CheckDir(dest, DefaultLimits); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range [][2]string{{"no-such-ref", ""}, {"--all", ""}, {"main", "../.."}, {"main", "missing"}} {
		if _, err := fetchAndCheck(t, repo, c[0], c[1], DefaultLimits); err == nil {
			t.Errorf("ref=%q subdir=%q accepted", c[0], c[1])
		}
	}
}

func TestCheckDir(t *testing.T) {
	for name, c := range map[string]struct {
		files map[string]string
		want  string
	}{
		"ok":              {map[string]string{"manifest.json": goodManifest, ".git/config": "x"}, ""},
		"no manifest":     {map[string]string{"master.c": ""}, "缺少"},
		"legacy manifest": {map[string]string{"manifest.json": `{"world_id":"x"}`}, "manifest_version"},
		"newer driver":    {map[string]string{"manifest.json": strings.Replace(goodManifest, `"driver_api":1`, `"driver_api":999`, 1)}, "driver"},
		"save":            {map[string]string{"manifest.json": goodManifest, "data/user/a.o": "{}"}, "運行資料"},
	} {
		dir := t.TempDir()
		writeFiles(t, dir, c.files)
		_, err := CheckDir(dir, DefaultLimits)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(c.want))) {
			t.Errorf("%s: %v", name, err)
		}
	}
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"manifest.json": goodManifest})
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "p")); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckDir(dir, DefaultLimits); !errors.Is(err, ErrRules) {
		t.Errorf("symlink: %v", err)
	}
}

// 現有的世界必須通過匯入規則
func TestRealWorldsPass(t *testing.T) {
	for _, world := range []string{"forgotten-space", "formosa-saga"} { // _template 的 world_id 是佔位值
		out, err := exec.Command("git", "ls-files", "-z", "--", "../../../mudlib/worlds/"+world).Output()
		if err != nil || len(out) == 0 {
			t.Skip("not a git checkout")
		}
		// 只複製版控中的檔案，工作目錄可能含執行時產生的資料
		dir := t.TempDir()
		for _, name := range strings.Split(strings.TrimRight(string(out), "\x00"), "\x00") {
			raw, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			writeFiles(t, dir, map[string]string{strings.TrimPrefix(name, "../../../mudlib/worlds/"+world+"/"): string(raw)})
		}
		if _, err := CheckDir(dir, DefaultLimits); err != nil {
			t.Errorf("%s: %v", world, err)
		}
	}
}
