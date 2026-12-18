package commands

import (
	"os"
	"path/filepath"
	"testing"
)

func TestE2EConfigDoctor(t *testing.T) {
	cr, err := runCmd(t, 200, `{}`, "config", "doctor")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if !cr.hitPath("/server") {
		t.Errorf("doctor should probe server scope GET /server; paths = %v", cr.Paths)
	}
	if !cr.hitPath("/servers") {
		t.Errorf("doctor should probe account scope GET /servers; paths = %v", cr.Paths)
	}
}

func TestConfigWritesHonourDryRun(t *testing.T) {
	for _, args := range [][]string{
		{"config", "add", "demo", "--server-token", "tok", "--dry-run"},
		{"config", "use", "demo", "--dry-run"},
		{"config", "remove", "demo", "--dry-run"},
	} {
		home := t.TempDir()
		t.Setenv("HOME", home)
		restore := silenceStdout()
		resetFlags(rootCmd)
		rootCmd.SetArgs(args)
		err := rootCmd.Execute()
		restore()
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		// runCmd resets HOME itself, so check the file path directly.
		if _, statErr := os.Stat(filepath.Join(home, ".config", "pmx")); !os.IsNotExist(statErr) {
			t.Errorf("%v: --dry-run touched the config directory (err=%v)", args, statErr)
		}
	}
}

func TestBouncesTagsDeprecatedAndHidden(t *testing.T) {
	if !bouncesTagsCmd.Hidden || bouncesTagsCmd.Deprecated == "" {
		t.Errorf("bounces tags should be hidden and deprecated")
	}
}
