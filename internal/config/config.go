// Package config is the pmx multi-project credential store. It mirrors the ddx
// config layer (atomic clicore writes, flag>env>file resolution) but carries
// the two Postmark token scopes per project. Neither token is mandatory at load
// time — a command requiring the server scope only needs server_token, and an
// account-scope command only needs account_token; the client raises a clear
// error at call time if the scope it needs is unset.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/BurntSushi/toml"
	cliconfig "github.com/nicolasacchi/clicore/config"
)

type Project struct {
	ServerToken  string `toml:"server_token,omitempty"`
	AccountToken string `toml:"account_token,omitempty"`
}

type Config struct {
	DefaultProject string              `toml:"default_project,omitempty"`
	Projects       map[string]*Project `toml:"projects,omitempty"`
}

// ErrNoConfig means the config file does not exist yet. Any other load error
// means a file that exists but cannot be read or parsed.
var ErrNoConfig = errors.New("no config file found — run 'pmx config add' to create one")

func configFilePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "pmx", "config.toml"), nil
}

func loadConfigFile() (*Config, error) {
	path, err := configFilePath()
	if err != nil {
		return nil, err
	}
	var cfg Config
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNoConfig
		}
		return nil, fmt.Errorf("cannot read %s: %w", path, cliconfig.SafeParseError(err))
	}
	return &cfg, nil
}

func saveConfigFile(cfg *Config) error {
	path, err := configFilePath()
	if err != nil {
		return err
	}
	// Atomic temp+rename (clicore) so an interrupted encode can't corrupt a
	// config that already holds credentials.
	return cliconfig.SaveTOML(path, cfg)
}

func resolveProject(cfg *Config, projectFlag string) *Project {
	if cfg == nil {
		return nil
	}
	if projectFlag != "" && cfg.Projects != nil {
		if p, ok := cfg.Projects[projectFlag]; ok {
			return p
		}
		return nil
	}
	if cfg.DefaultProject != "" && cfg.Projects != nil {
		if p, ok := cfg.Projects[cfg.DefaultProject]; ok {
			return p
		}
	}
	return nil
}

// projectFor returns the project to read credentials from, nil when there is
// none. A file that is there but cannot be read is an error, and so is a
// --project that is not in it: falling back to the environment would use the
// credentials of another account without a word.
func projectFor(projectFlag string) (*Project, error) {
	cfg, err := loadConfigFile()
	if err != nil {
		_, pathErr := configFilePath()
		if pathErr == nil && !errors.Is(err, ErrNoConfig) && !errors.Is(err, syscall.ENOTDIR) {
			return nil, err
		}
		if projectFlag != "" {
			return nil, fmt.Errorf("project %q not found: there is no config file", projectFlag)
		}
		return nil, nil
	}
	p := resolveProject(cfg, projectFlag)
	if p == nil && projectFlag != "" {
		return nil, fmt.Errorf("project %q not found in the config file ('pmx config list' shows the names)", projectFlag)
	}
	return p, nil
}

// Credentials holds the resolved Postmark tokens (either may be empty).
type Credentials struct {
	ServerToken  string
	AccountToken string
}

// LoadCredentials resolves both tokens from flag > env > config file. It never
// fails for a missing token — the per-scope check happens at request time.
func LoadCredentials(serverFlag, accountFlag, projectFlag string) (*Credentials, error) {
	p, err := projectFor(projectFlag)
	if err != nil {
		return nil, err
	}
	return &Credentials{
		ServerToken:  cliconfig.FirstNonEmpty(serverFlag, os.Getenv("POSTMARK_SERVER_TOKEN"), tokenOf(p, ScopeServerToken)),
		AccountToken: cliconfig.FirstNonEmpty(accountFlag, os.Getenv("POSTMARK_ACCOUNT_TOKEN"), tokenOf(p, ScopeAccountToken)),
	}, nil
}

// tokenKind distinguishes which project token to read.
type tokenKind int

const (
	ScopeServerToken tokenKind = iota
	ScopeAccountToken
)

func tokenOf(p *Project, kind tokenKind) string {
	if p == nil {
		return ""
	}
	if kind == ScopeServerToken {
		return p.ServerToken
	}
	return p.AccountToken
}

// AddProject creates or updates a project, MERGING token fields: a non-empty
// token overwrites that scope, an empty one leaves the existing value intact.
// So `config add prod --account-token X` then `config add prod --server-token Y`
// yields a project holding both, instead of the second call wiping the first.
func AddProject(name, serverToken, accountToken string) error {
	cfg, err := loadConfigFile()
	if errors.Is(err, ErrNoConfig) {
		cfg = &Config{}
	} else if err != nil {
		// The file exists but cannot be read or parsed: saving an empty config
		// over it would erase every stored token.
		return err
	}
	if cfg.Projects == nil {
		cfg.Projects = make(map[string]*Project)
	}
	p := cfg.Projects[name]
	if p == nil {
		p = &Project{}
	}
	if serverToken != "" {
		p.ServerToken = serverToken
	}
	if accountToken != "" {
		p.AccountToken = accountToken
	}
	cfg.Projects[name] = p
	if cfg.DefaultProject == "" {
		cfg.DefaultProject = name
	}
	return saveConfigFile(cfg)
}

// CheckProject reports the same error RemoveProject / SetDefaultProject would
// return when the named project does not exist, without changing anything.
// It lets --dry-run fail like the real run.
func CheckProject(name string) error {
	_, err := loadExistingProject(name)
	return err
}

func loadExistingProject(name string) (*Config, error) {
	cfg, err := loadConfigFile()
	if err != nil {
		return nil, err
	}
	if _, ok := cfg.Projects[name]; !ok {
		return nil, fmt.Errorf("project %q not found", name)
	}
	return cfg, nil
}

func RemoveProject(name string) error {
	cfg, err := loadExistingProject(name)
	if err != nil {
		return err
	}
	delete(cfg.Projects, name)
	if cfg.DefaultProject == name {
		cfg.DefaultProject = ""
		for k := range cfg.Projects {
			cfg.DefaultProject = k
			break
		}
	}
	if len(cfg.Projects) == 0 {
		cfg.Projects = nil
	}
	return saveConfigFile(cfg)
}

func SetDefaultProject(name string) error {
	cfg, err := loadExistingProject(name)
	if err != nil {
		return err
	}
	cfg.DefaultProject = name
	return saveConfigFile(cfg)
}

func ListProjects() (*Config, error) {
	return loadConfigFile()
}

// MaskKey renders a non-revealing preview for `config list`.
func MaskKey(key string) string {
	if key == "" {
		return ""
	}
	if len(key) <= 10 {
		return "***"
	}
	return key[:8] + "***" + key[len(key)-4:]
}
