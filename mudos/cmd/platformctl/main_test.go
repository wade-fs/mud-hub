package main

import (
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommands(t *testing.T) {
	path := filepath.Join(t.TempDir(), "accounts.json")
	do := func(stdin string, args ...string) (string, error) {
		var out strings.Builder
		err := run(append([]string{"-accounts", path}, args...), strings.NewReader(stdin), &out)
		return out.String(), err
	}
	if _, err := do("first-password-1\n", "create", "boss"); err != nil {
		t.Fatal(err)
	}
	if _, err := do("second-password-2\n", "passwd", "boss"); err != nil {
		t.Fatal(err)
	}
	if _, err := do("", "disable", "boss"); err != nil {
		t.Fatal(err)
	}
	if out, err := do("", "list"); err != nil || !strings.Contains(out, "boss (已停用)") || strings.Contains(out, "$2a$") {
		t.Fatalf("%q %v", out, err)
	}
	for _, args := range [][]string{{"enable", "nobody"}, {"nonsense", "x"}, {"create"}} {
		if _, err := do("", args...); err == nil {
			t.Errorf("%v succeeded", args)
		}
	}
	if err := run(nil, strings.NewReader(""), io.Discard); err == nil {
		t.Error("no arguments succeeded")
	}
}
