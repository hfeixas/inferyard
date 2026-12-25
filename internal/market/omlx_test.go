package market

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestOMLXHeadlessModelScope(t *testing.T) {
	dir := "/private/managed engines/omlx"
	args := omlxCommand(dir, "/local models/selected/m-123", "m-123", 39100, 4096)
	if args[0] != dir+"/oMLX.app/Contents/MacOS/omlx-cli" || args[1] != "serve" {
		t.Fatalf("not using the bundled foreground CLI: %q", args)
	}
	for _, flag := range []string{"--headless", "--no-hf-cache", "--no-cache"} {
		if !slices.Contains(args, flag) {
			t.Errorf("missing %s in %q", flag, args)
		}
	}
	for flag, want := range map[string]string{
		"--host": "127.0.0.1", "--port": "39100",
		"--base-path": dir + "/data", "--model-dir": "/local models/selected",
	} {
		i := slices.Index(args, flag)
		if i < 0 || i+1 >= len(args) || args[i+1] != want {
			t.Errorf("want %s %q in %q", flag, want, args)
		}
	}
}

func TestOMLXBundleBoundaries(t *testing.T) {
	image := t.TempDir()
	app := filepath.Join(image, "oMLX.app")
	cli := filepath.Join(app, omlxCLI)
	if err := os.MkdirAll(filepath.Dir(cli), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cli, []byte("executable"), 0700); err != nil {
		t.Fatal(err)
	}
	link := func(target, path string) {
		t.Helper()
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	link("omlx-cli", filepath.Join(filepath.Dir(cli), "alias"))
	link("../MacOS/alias", filepath.Join(filepath.Dir(cli), "runtime"))
	if err := validateOMLXApp(app); err != nil {
		t.Fatalf("rejected internal alias chain: %v", err)
	}
	link(app, filepath.Join(image, "redirect"))
	if err := validateOMLXApp(filepath.Join(image, "redirect")); err == nil {
		t.Fatal("followed a redirected app root")
	}
	outside := filepath.Join(image, "outside")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"../outside", outside, "Contents", "missing"} {
		bad := filepath.Join(app, "bad")
		link(target, bad)
		if err := validateOMLXApp(app); err == nil {
			t.Errorf("accepted unsafe link to %q", target)
		}
		if err := os.Remove(bad); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Truncate(cli, 2<<30+1); err != nil {
		t.Fatal(err)
	}
	if err := validateOMLXApp(app); err == nil {
		t.Fatal("accepted oversized app")
	}
}
