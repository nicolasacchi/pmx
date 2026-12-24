package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nicolasacchi/pmx/internal/config"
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
		if args[1] != "add" {
			if err := config.AddProject("demo", "tok", ""); err != nil {
				t.Fatal(err)
			}
		}
		before, _ := os.ReadFile(filepath.Join(home, ".config", "pmx", "config.toml"))
		restore := silenceStdout()
		resetFlags(rootCmd)
		rootCmd.SetArgs(args)
		err := rootCmd.Execute()
		restore()
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		after, readErr := os.ReadFile(filepath.Join(home, ".config", "pmx", "config.toml"))
		if args[1] == "add" {
			if !os.IsNotExist(readErr) {
				t.Errorf("%v: --dry-run created the config file (err=%v)", args, readErr)
			}
		} else if string(before) != string(after) {
			t.Errorf("%v: --dry-run modified the config file", args)
		}
	}
}

func TestBouncesTagsDeprecatedAndHidden(t *testing.T) {
	if !bouncesTagsCmd.Hidden || bouncesTagsCmd.Deprecated == "" {
		t.Errorf("bounces tags should be hidden and deprecated")
	}
}

func TestConfigDryRunValidatesProjectExists(t *testing.T) {
	for _, verb := range []string{"use", "remove"} {
		for _, seed := range []bool{false, true} {
			home := t.TempDir()
			t.Setenv("HOME", home)
			if seed {
				if err := config.AddProject("other", "tok", ""); err != nil {
					t.Fatal(err)
				}
			}
			restore := silenceStdout()
			resetFlags(rootCmd)
			rootCmd.SetArgs([]string{"config", verb, "zz-not-a-project", "--dry-run"})
			err := rootCmd.Execute()
			restore()
			if err == nil || (!strings.Contains(err.Error(), "not found") && !strings.Contains(err.Error(), "no config file")) {
				t.Errorf("config %s --dry-run (config file=%v): want not-found error, got %v", verb, seed, err)
			}
		}
	}
}

func TestConfigDryRunExistingProjectLeavesConfigUntouched(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := config.AddProject("demo", "tok", ""); err != nil {
		t.Fatal(err)
	}
	if err := config.AddProject("second", "tok2", ""); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".config", "pmx", "config.toml")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"use", "remove"} {
		restore := silenceStdout()
		resetFlags(rootCmd)
		rootCmd.SetArgs([]string{"config", verb, "second", "--dry-run"})
		err := rootCmd.Execute()
		restore()
		if err != nil {
			t.Fatalf("config %s existing --dry-run: %v", verb, err)
		}
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Errorf("dry-run modified the config file")
	}
}

// A config file that exists but does not parse must never be replaced: it still
// holds the user's tokens.
func TestConfigRefusesUnparsableFile(t *testing.T) {
	const broken = "[projects.old]\nserver_token = \"keep-this-secret\"\naccount_token = \"unclosed\n"
	for _, args := range [][]string{
		{"config", "add", "new", "--server-token", "tok"},
		{"config", "use", "old"},
		{"config", "remove", "old"},
		{"config", "list"},
		{"config", "current"},
	} {
		home := t.TempDir()
		t.Setenv("HOME", home)
		path := filepath.Join(home, ".config", "pmx", "config.toml")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
			t.Fatal(err)
		}
		restore := silenceStdout()
		resetFlags(rootCmd)
		rootCmd.SetArgs(args)
		err := rootCmd.Execute()
		restore()
		if err == nil || !strings.Contains(err.Error(), "cannot read "+path) {
			t.Errorf("%v: err = %v, want a parse error that names the file", args, err)
		} else if strings.Contains(err.Error(), "keep-this-secret") {
			t.Errorf("%v: the error shows a token: %v", args, err)
		}
		if after, _ := os.ReadFile(path); string(after) != broken {
			t.Errorf("%v: the file was changed", args)
		}
	}
}
