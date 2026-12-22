package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

const (
	DefaultIntervalSecs = 300
)

var AllowedIntervalSecs = []int{300, 600, 900, 1800, 3600}

type Repo struct {
	Path            string `json:"path"`
	LastRemoteSHA   string `json:"last_remote_sha,omitempty"`
	LastNotifiedSHA string `json:"last_notified_sha,omitempty"`
	LastBehind      int    `json:"last_behind,omitempty"`
}

type Config struct {
	IntervalSecs  int    `json:"interval_secs"`
	Notify        bool   `json:"notify"`
	LastBrowseDir string `json:"last_browse_dir,omitempty"`
	Repos         []Repo `json:"repos"`
}

func Default() Config {
	return Config{
		IntervalSecs: DefaultIntervalSecs,
		Notify:       true,
		Repos:        []Repo{},
	}
}

func Path() string {
	base := os.Getenv("APPDATA")
	if base == "" {
		base = "."
	}
	return filepath.Join(base, "git-watch-go", "config.json")
}

func legacyPath() string {
	base := os.Getenv("APPDATA")
	if base == "" {
		base = "."
	}
	return filepath.Join(base, "git-watch", "config.json")
}

func Load() Config {
	if cfg, ok := readConfig(Path()); ok {
		return cfg
	}
	if cfg, ok := readConfig(legacyPath()); ok {
		_ = Save(cfg)
		return cfg
	}
	return Default()
}

func Save(cfg Config) error {
	cfg = normalize(cfg)
	path := Path()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readConfig(path string) (Config, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, false
	}
	cfg := Default()
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, false
	}
	return normalize(cfg), true
}

func (c *Config) AddRepo(path string) bool {
	path = NormalizePath(path)
	if path == "" {
		return false
	}
	for _, repo := range c.Repos {
		if SamePath(repo.Path, path) {
			return false
		}
	}
	c.Repos = append(c.Repos, Repo{Path: path})
	return true
}

func (c *Config) RemoveRepo(path string) {
	kept := c.Repos[:0]
	for _, repo := range c.Repos {
		if !SamePath(repo.Path, path) {
			kept = append(kept, repo)
		}
	}
	c.Repos = kept
}

func (c Config) Clone() Config {
	cloned := c
	cloned.Repos = append([]Repo(nil), c.Repos...)
	return cloned
}

func (c *Config) Repo(path string) *Repo {
	for i := range c.Repos {
		if SamePath(c.Repos[i].Path, path) {
			return &c.Repos[i]
		}
	}
	return nil
}

func NormalizePath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	path = filepath.Clean(path)
	return strings.TrimRight(path, `\/`)
}

func SamePath(a, b string) bool {
	return strings.EqualFold(NormalizePath(a), NormalizePath(b))
}

func DisplayName(path string) string {
	name := filepath.Base(NormalizePath(path))
	if name == "" || name == "." || name == string(filepath.Separator) {
		return path
	}
	return name
}

func NormalizeInterval(secs int) int {
	if secs <= 0 {
		return DefaultIntervalSecs
	}
	best := AllowedIntervalSecs[0]
	for _, item := range AllowedIntervalSecs {
		if item == secs {
			return item
		}
		if abs(item-secs) < abs(best-secs) {
			best = item
		}
	}
	return best
}

func abs(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

func normalize(cfg Config) Config {
	cfg.IntervalSecs = NormalizeInterval(cfg.IntervalSecs)
	if cfg.Repos == nil {
		cfg.Repos = []Repo{}
	}
	for i := range cfg.Repos {
		cfg.Repos[i].Path = NormalizePath(cfg.Repos[i].Path)
	}
	cfg.LastBrowseDir = NormalizePath(cfg.LastBrowseDir)
	return cfg
}
