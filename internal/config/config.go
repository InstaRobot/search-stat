package config

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/InstaRobot/search-stat/internal/budget"
)

type Region struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type AccessKey struct {
	ID      string `json:"id"`
	KeyFile string `json:"key_file"`
	Key     string `json:"-"`
}

type Source struct {
	Enabled bool `json:"enabled"`
}

func (s Source) Status() string {
	if s.Enabled {
		return "configured"
	}
	return "not_configured"
}

type Wordstat struct {
	Source
	FolderID string            `json:"folder_id,omitempty"`
	KeyFile  string            `json:"key_file"`
	Key      string            `json:"-"`
	Markets  map[string]Region `json:"markets"`
}

type GoogleTrendsRSS struct {
	Source
	Markets map[string]bool
}

type Config struct {
	Limits          budget.Policy
	Listen          string
	AllowedOrigins  map[string]bool
	Agents          []AccessKey
	Wordstat        Wordstat
	GoogleTrendsRSS GoogleTrendsRSS
}

const envName = "SEARCH_STAT_CONFIG"

type fileConfig struct {
	Limits         budget.Policy `json:"limits"`
	Listen         string        `json:"listen"`
	AllowedOrigins []string      `json:"allowed_origins"`
	Agents         []AccessKey   `json:"agents"`
	Wordstat       Wordstat      `json:"wordstat"`
	RSS            struct {
		Source
		Markets []string `json:"markets"`
	} `json:"google_trends_rss"`
}

var country = regexp.MustCompile(`^[A-Z]{2}$`)

func readFile(path string) (*fileConfig, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New(envName)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New(envName)
	}
	defer func() { _ = f.Close() }() // Read-only file, decoding errors are checked below.
	raw := new(fileConfig)
	if !decodeJSON(f, raw) {
		return nil, errors.New(envName)
	}
	return raw, nil
}

func (raw *fileConfig) validListen() bool {
	host, port, err := net.SplitHostPort(raw.Listen)
	return err == nil && validHost(host) && validPort(port)
}

// Listen returns the server's address without reading any key. A key file
// replaced after the start must not make the running server look unhealthy.
func Listen() (string, error) {
	path, useFile := os.LookupEnv(envName)
	if !useFile {
		return environmentListen, nil
	}
	raw, err := readFile(path)
	if err != nil {
		return "", err
	}
	if !raw.validListen() {
		return "", errors.New("listen")
	}
	return raw.Listen, nil
}

// Load validates all runtime settings before the caller opens a listener.
// Never propagate decoder or filesystem errors containing input values.
func Load() (*Config, error) {
	path, useFile := os.LookupEnv(envName)
	if !useFile {
		return loadEnvironment()
	}
	raw, err := readFile(path)
	if err != nil {
		return nil, err
	}
	if !validLimits(raw.Limits) {
		return nil, errors.New("limits")
	}
	if !raw.validListen() {
		return nil, errors.New("listen")
	}
	c := &Config{
		Limits:         raw.Limits,
		Listen:         raw.Listen,
		AllowedOrigins: make(map[string]bool),
		Agents:         raw.Agents,
		Wordstat:       raw.Wordstat,
		GoogleTrendsRSS: GoogleTrendsRSS{
			Source:  raw.RSS.Source,
			Markets: make(map[string]bool),
		},
	}
	for _, origin := range raw.AllowedOrigins {
		if !validOrigin(origin) {
			return nil, errors.New("allowed_origins")
		}
		c.AllowedOrigins[origin] = true
	}

	dir := filepath.Dir(path)
	if err := loadAgents(dir, c.Agents); err != nil {
		return nil, err
	}
	if c.Wordstat.Enabled {
		if err := c.Wordstat.load(dir); err != nil {
			return nil, err
		}
		for _, a := range c.Agents {
			if a.Key == c.Wordstat.Key {
				return nil, errors.New("wordstat.key_file")
			}
		}
	}
	for _, market := range raw.RSS.Markets {
		if !country.MatchString(market) {
			return nil, errors.New("google_trends_rss.markets")
		}
		c.GoogleTrendsRSS.Markets[market] = true
	}
	if raw.RSS.Enabled && len(raw.RSS.Markets) == 0 {
		return nil, errors.New("google_trends_rss.markets")
	}
	return c, nil
}

func decodeJSON(r io.Reader, dst any) bool {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	return dec.Decode(dst) == nil && dec.Decode(new(any)) == io.EOF
}

func validOrigin(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && origin == "https://"+u.Host && validHost(u.Hostname()) &&
		!strings.HasSuffix(u.Host, ":") && (u.Port() == "" || validPort(u.Port()))
}

func loadAgents(dir string, agents []AccessKey) error {
	if len(agents) == 0 {
		return errors.New("agents")
	}
	ids, keys := make(map[string]bool), make(map[string]bool)
	for i := range agents {
		a := &agents[i]
		if strings.TrimSpace(a.ID) == "" || ids[a.ID] {
			return errors.New("agents.id")
		}
		ids[a.ID] = true
		a.KeyFile, a.Key = readKey(dir, a.KeyFile)
		if a.Key == "" || keys[a.Key] {
			return errors.New("agents.key_file")
		}
		keys[a.Key] = true
	}
	return nil
}

func (w *Wordstat) load(dir string) error {
	if w.FolderID != "" && !validToken(w.FolderID) {
		return errors.New("wordstat.folder_id")
	}
	w.KeyFile, w.Key = readKey(dir, w.KeyFile)
	if w.Key == "" {
		return errors.New("wordstat.key_file")
	}
	if len(w.Markets) == 0 {
		return errors.New("wordstat.markets")
	}
	for code, r := range w.Markets {
		if !country.MatchString(code) || !r.valid() {
			return errors.New("wordstat.markets")
		}
	}
	return nil
}

func (r Region) valid() bool {
	return strings.TrimSpace(r.ID) != "" && strings.TrimSpace(r.Label) != ""
}

func readKey(dir, path string) (string, string) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return path, ""
	}
	key := strings.TrimSuffix(string(data), "\n")
	if len(key) < len(data) {
		key = strings.TrimSuffix(key, "\r")
	}
	if !validToken(key) {
		return path, ""
	}
	return path, key
}

const maxBudget = 1<<53 - 1

func validLimits(p budget.Policy) bool {
	for _, n := range []*int64{p.Default, p.Maximum, p.Daily} {
		if n != nil && (*n < 0 || *n > maxBudget) {
			return false
		}
	}
	return p.Default == nil || p.Maximum == nil || *p.Default <= *p.Maximum
}

func validPort(s string) bool {
	n, err := strconv.ParseUint(s, 10, 16)
	return err == nil && n != 0
}

var label = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func validHost(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	if len(host) > 253 || strings.Trim(host, "0123456789.") == "" {
		return false
	}
	for _, part := range strings.Split(host, ".") {
		if !label.MatchString(part) {
			return false
		}
	}
	return true
}
