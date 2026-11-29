package nativeconfig

import (
	"strings"
	"testing"
)

func TestStrictNativeRecipes(t *testing.T) {
	good := "version=1\n[programs.shell]\nrole='shell'\nfresh_argv=['/bin/sh','-c','printf literal']\ncwd='.'\n"
	c, err := Decode(strings.NewReader(good))
	if err != nil {
		t.Fatal(err)
	}
	d, err := c.Resolve("shell", "workspace", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Args) != 2 || d.Args[1] != "printf literal" {
		t.Fatal("argv was shell-split")
	}
	for _, bad := range []string{strings.Replace(good, "version=1", "version=2", 1), good + "unknown=true\n", good + "cwd='nested'\n", strings.Replace(good, "cwd='.'", "cwd='/'", 1), strings.Repeat("x", (64<<10)+1)} {
		if _, err = Decode(strings.NewReader(bad)); err == nil {
			t.Fatal("invalid config accepted")
		}
	}
}

func TestBindingsOnlyConfigInheritsRecipesAndRejectsUnknownKeyboardFields(t *testing.T) {
	c, err := Decode(strings.NewReader("version=1\n[bindings]\n'buffer.pick'='ctrl+b'\n[keyboard]\nprefix='ctrl+x'\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Programs) != 3 || c.Bindings["buffer.pick"] != "ctrl+b" || c.Keyboard.Prefix != "ctrl+x" {
		t.Fatal("key-only config lost defaults")
	}
	if _, err = Decode(strings.NewReader("version=1\n[keyboard]\nunknown=true\n")); err == nil {
		t.Fatal("unknown keyboard field accepted")
	}
}
