package repository

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func update(t *testing.T, d *Deployer, id, ref string) error {
	t.Helper()
	plan, err := d.PrepareUpdate(context.Background(), id, ref)
	if err != nil {
		return err
	}
	defer plan.Close()
	return plan.Apply()
}

func read(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestUpdateKeepsDataAndBacksUp(t *testing.T) {
	repo := newRepo(t, map[string]string{"manifest.json": goodManifest, "master.c": "v1", "gone.c": "x"})
	first := run(t, repo, "rev-parse", "HEAD")
	d := testDeployer(t)
	if err := deploy(t, d, repo, "derived"); err != nil {
		t.Fatal(err)
	}
	world := d.worldDir("derived")
	save := filepath.Join(d.DataDir, "derived", "user", "hero.o")
	writeFiles(t, d.DataDir, map[string]string{"derived/user/hero.o": "SAVE"})
	if err := update(t, d, "derived", "main"); err == nil {
		t.Fatal("updated to the same commit")
	}
	writeFiles(t, repo, map[string]string{"master.c": "v2", "new.c": "n"})
	if err := os.Remove(filepath.Join(repo, "gone.c")); err != nil {
		t.Fatal(err)
	}
	second := commitAll(t, repo, "v2")

	if r, c, err := d.Status("derived"); err != nil || r.Commit != first || !c.Empty() {
		t.Fatalf("%+v %+v %v", r.Commit, c, err)
	}
	if err := update(t, d, "derived", "main"); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(world, "master.c")) != "v2" || read(t, save) != "SAVE" {
		t.Fatal("update wrong or data touched")
	}
	if _, err := os.Stat(filepath.Join(world, "gone.c")); err == nil {
		t.Error("deleted file survived")
	}
	r, c, err := d.Status("derived")
	if err != nil || r.Commit != second || !c.Empty() || r.SourceID != "upstream" {
		t.Fatalf("%+v %+v %v", r, c, err)
	}
	backups, _ := os.ReadDir(filepath.Join(d.WorldsDir, backupDir))
	if len(backups) != 1 || read(t, filepath.Join(d.WorldsDir, backupDir, backups[0].Name(), "master.c")) != "v1" {
		t.Fatalf("backups: %v", backups)
	}
	// 可以回到舊版本
	if err := update(t, d, "derived", first); err != nil || read(t, filepath.Join(world, "master.c")) != "v1" {
		t.Fatalf("rollback: %v", err)
	}
}

func TestUpdateRefusesLocalChanges(t *testing.T) {
	repo := newRepo(t, map[string]string{"manifest.json": goodManifest, "master.c": "v1", "keep.c": "k"})
	d := testDeployer(t)
	if err := deploy(t, d, repo, "derived"); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, repo, map[string]string{"master.c": "v2"})
	commitAll(t, repo, "v2")
	world := d.worldDir("derived")

	// 準備之後才發生的編輯也要擋下
	plan, err := d.PrepareUpdate(context.Background(), "derived", "main")
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, world, map[string]string{"master.c": "edited in web IDE"})
	if err := plan.Apply(); !errors.Is(err, ErrLocalChanges) {
		t.Fatalf("apply: %v", err)
	}
	plan.Close()

	writeFiles(t, world, map[string]string{"extra.c": "mine"})
	if err := os.Remove(filepath.Join(world, "keep.c")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hostname", filepath.Join(world, "link")); err != nil {
		t.Fatal(err)
	}
	_, c, err := d.Status("derived")
	if err != nil || !slices.Equal(c.Added, []string{"extra.c", "link"}) || !slices.Equal(c.Modified, []string{"master.c"}) || !slices.Equal(c.Deleted, []string{"keep.c"}) {
		t.Fatalf("%+v %v", c, err)
	}
	if err := update(t, d, "derived", "main"); !errors.Is(err, ErrLocalChanges) {
		t.Fatalf("update: %v", err)
	}
	if read(t, filepath.Join(world, "master.c")) != "edited in web IDE" || read(t, filepath.Join(world, "extra.c")) != "mine" {
		t.Fatal("local changes lost")
	}
}

func TestUpdateRefusesOtherWorldsAndBadContent(t *testing.T) {
	repo := newRepo(t, map[string]string{"manifest.json": goodManifest, "master.c": "v1"})
	d := testDeployer(t)
	if err := deploy(t, d, repo, "derived"); err != nil {
		t.Fatal(err)
	}
	before := snapshotDir(t, d.worldDir("derived"))
	writeFiles(t, repo, map[string]string{"manifest.json": strings.Replace(goodManifest, `"upstream"`, `"another"`, 1)})
	commitAll(t, repo, "different world")
	if err := update(t, d, "derived", "main"); err == nil {
		t.Error("updated to a different world")
	}
	writeFiles(t, repo, map[string]string{"manifest.json": goodManifest, "data/user/admin.o": "{}"})
	commitAll(t, repo, "bad content")
	if err := update(t, d, "derived", "main"); !errors.Is(err, ErrRules) {
		t.Errorf("bad content: %v", err)
	}
	after := snapshotDir(t, d.worldDir("derived"))
	if len(after) != len(before) || after["manifest.json"] != before["manifest.json"] {
		t.Error("world changed after refused updates")
	}
	for _, id := range []string{"nope", "../derived", ".staging", ""} {
		if _, _, err := d.Status(id); err == nil {
			t.Errorf("status %q", id)
		}
	}
}
