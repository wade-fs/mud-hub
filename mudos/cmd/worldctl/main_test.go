package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type fixture struct {
	t                  *testing.T
	repo, worlds, data string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	f := &fixture{t: t, repo: filepath.Join(root, "repo"), worlds: filepath.Join(root, "worlds"), data: filepath.Join(root, "data")}
	for _, dir := range []string{f.repo, f.worlds, f.data} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.git("init", "-q", "-b", "main")
	f.write("manifest.json", `{"manifest_version":1,"world_id":"story","version":"1.0.0","name":"S","features":{"platform_auth":true}}`)
	f.write("master.c", "// v1")
	f.commit()
	return f
}

func (f *fixture) git(args ...string) {
	f.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = f.repo
	if out, err := cmd.CombinedOutput(); err != nil {
		f.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func (f *fixture) write(name, content string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.repo, name), []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) commit() {
	f.git("add", "-A")
	f.git("commit", "-q", "-m", "c")
}

func (f *fixture) ctl(stdin string, args ...string) (string, error) {
	var out strings.Builder
	if args[0] != "check" {
		args = append(args, "-worlds", f.worlds, "-data", f.data)
	}
	err := run(context.Background(), args, strings.NewReader(stdin), &out)
	return out.String(), err
}

func TestDeployNeedsConfirmation(t *testing.T) {
	f := newFixture(t)
	if out, err := f.ctl("", "check", f.repo); err != nil || !strings.Contains(out, "world_id=story") {
		t.Fatalf("%q %v", out, err)
	}
	for _, answer := range []string{"", "y\n", "no\n"} {
		if _, err := f.ctl(answer, "deploy", f.repo, "-id", "story-a", "-ref", "main"); err == nil {
			t.Fatalf("deployed after %q", answer)
		}
		if _, err := os.Stat(filepath.Join(f.worlds, "story-a")); err == nil {
			t.Fatal("world created without confirmation")
		}
	}
	out, err := f.ctl("yes\n", "deploy", "-id", "story-a", "-ref", "main", f.repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"完整信任", "平台帳號", "platform_auth"} {
		if !strings.Contains(out, want) {
			t.Errorf("summary lacks %q: %s", want, out)
		}
	}
	if _, err := os.Stat(filepath.Join(f.worlds, "story-a", "master.c")); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"deploy", f.repo, "-ref", "main"}, {"deploy", f.repo, "-id", "x"}, {"unknown"}, {"deploy", f.repo, "-id", "story-a", "-ref", "main", "-yes"}} {
		if _, err := f.ctl("", args...); err == nil {
			t.Errorf("%v succeeded", args)
		}
	}
}

func TestStatusAndUpdateCommands(t *testing.T) {
	f := newFixture(t)
	if _, err := f.ctl("", "deploy", f.repo, "-id", "story-a", "-ref", "main", "-yes"); err != nil {
		t.Fatal(err)
	}
	f.write("master.c", "// v2")
	f.commit()
	if out, err := f.ctl("", "status", "story-a"); err != nil || !strings.Contains(out, "本機修改: 無") {
		t.Fatalf("%q %v", out, err)
	}
	if _, err := f.ctl("no\n", "update", "story-a", "-ref", "main"); err == nil {
		t.Fatal("updated without confirmation")
	}
	master := filepath.Join(f.worlds, "story-a", "master.c")
	if got, _ := os.ReadFile(master); string(got) != "// v1" {
		t.Fatalf("changed: %q", got)
	}
	if _, err := f.ctl("yes\n", "update", "story-a", "-ref", "main"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(master); string(got) != "// v2" {
		t.Fatalf("not updated: %q", got)
	}
	if err := os.WriteFile(master, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, _ := f.ctl("", "status", "story-a"); !strings.Contains(out, `修改: "master.c"`) {
		t.Errorf("status: %q", out)
	}
}
