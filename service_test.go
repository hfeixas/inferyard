package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestServiceFiles(t *testing.T) {
	s := service{kind: "agent", exe: "/opt/my tools/switchyard", args: []string{"--gateway", "http://10.0.0.5:4141", "--name", `a "b" & <c> 100% $HOME`}, home: "/home/me"}
	want := `ExecStart="/opt/my tools/switchyard" agent --gateway http://10.0.0.5:4141 --name "a \"b\" & <c> 100%% $$HOME"`
	if !strings.Contains(s.unit(), want+"\n") {
		t.Errorf("got\n%s\nwant\n%s", s.unit(), want)
	}
	if !strings.Contains(s.plist(), "<string>a &#34;b&#34; &amp; &lt;c&gt; 100% $HOME</string>") {
		t.Error(s.plist())
	}
	if runtime.GOOS == "darwin" {
		path := filepath.Join(t.TempDir(), "x.plist")
		os.WriteFile(path, []byte(s.plist()), 0o600)
		if out, err := exec.Command("plutil", "-lint", path).CombinedOutput(); err != nil {
			t.Errorf("%s", out)
		}
	}
}

func TestInstallSaysWhatIsMissing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SWITCHYARD_JOIN", "")
	t.Setenv("SWITCHYARD_GATEWAY", "")
	for _, args := range [][]string{nil, {"door"}, {"agent"}, {"agent", "--gateway", "http://10.0.0.5:4141"}, {"agent", "--gateway", "http://10.0.0.5:4141", "--token-file", "/no/such/file"}} {
		if err := install(t.Context(), args); err == nil {
			t.Errorf("install %v: no complaint", args)
		}
	}
}
