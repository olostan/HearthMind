// Package config loads the operator-owned boot configuration (hearthmind.yaml).
// Household policy (cameras, permissions, pause) lives in the database and is
// never overwritten from this file.
package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Duration accepts Go duration strings such as "90s" in YAML.
type Duration time.Duration

func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// Std returns the standard library value.
func (d Duration) Std() time.Duration { return time.Duration(d) }

type Volume struct {
	Name string `yaml:"name"`
	Path string `yaml:"path"`
}

type Processor struct {
	Version  string `yaml:"version"`
	ModelRev string `yaml:"model_rev"`
	// Params is opaque processor configuration; it is part of the config hash.
	Params map[string]any `yaml:"params"`
}

type ModelServer struct {
	URL string `yaml:"url"`
	// Trusted records that the operator enrolled this server for household
	// text and frames. Loopback alone is not trust.
	Trusted    bool   `yaml:"trusted"`
	APIKeyFile string `yaml:"api_key_file"`
	Chat       string `yaml:"chat_preset"`
	Describe   string `yaml:"describe_preset"`
	// Story writes daily stories from description text; empty uses Chat.
	Story string `yaml:"story_preset"`
	// DescribeHours limits descriptions to a daily "HH:MM-HH:MM" window in the
	// configured timezone, for a model server that people also use. Empty: any time.
	DescribeHours string `yaml:"describe_hours"`
	// DescribeParallel is how many clips are described at once. It helps only
	// if the model server preset serves that many requests side by side.
	DescribeParallel int `yaml:"describe_parallel"`
}

type Embedding struct {
	URL   string `yaml:"url"`
	Model string `yaml:"model"`
	// MinSimilarity is the cosine floor for a semantic search hit. It depends
	// on the model and is uncalibrated until measured on a household corpus.
	MinSimilarity float64 `yaml:"min_similarity"`
}

// Push sends payload-free wake-up requests to browser push services. It is the
// only outbound traffic of the core and is off unless enabled: the push service
// learns when something happened, never what.
type Push struct {
	Enabled      bool     `yaml:"enabled"`
	Contact      string   `yaml:"contact"`
	AllowedHosts []string `yaml:"allowed_hosts"`
}

// Cloud is an optional external provider used only to route questions. It also
// has to be switched on by an administrator in the app.
type Cloud struct {
	URL        string `yaml:"url"`
	Model      string `yaml:"model"`
	APIKeyFile string `yaml:"api_key_file"`
}

// Backup is off until Dir and at least one age recipient are set. Put Dir on a
// different disk from the data.
type Backup struct {
	Dir             string   `yaml:"dir"`
	Recipients      []string `yaml:"recipients"`
	At              string   `yaml:"at"`
	KeepDaily       int      `yaml:"keep_daily"`
	KeepWeekly      int      `yaml:"keep_weekly"`
	IncludeEvidence bool     `yaml:"include_evidence"`
}

type Compute struct {
	Coordinator string            `yaml:"coordinator"`
	URL         string            `yaml:"url"`
	Owner       string            `yaml:"owner"`
	Resources   map[string]string `yaml:"resources"`
	MaxHold     Duration          `yaml:"max_hold"`
	Wait        Duration          `yaml:"interactive_wait"`
	BatchWait   Duration          `yaml:"batch_wait"`
}

// LAN is a second, HTTPS-only listener for phones on the home network. It does
// not serve the worker interface or metrics.
type LAN struct {
	Listen  string `yaml:"listen"`
	TLSCert string `yaml:"tls_cert"`
	TLSKey  string `yaml:"tls_key"`
}

// RingControl reaches the Ring adapter's loopback setup interface.
type RingControl struct {
	URL       string `yaml:"url"`
	TokenFile string `yaml:"token_file"`
}

// ModelCatalog tells the core which pinned models exist and are downloaded, so
// an administrator can choose between them in the web app.
type ModelCatalog struct {
	Lock string `yaml:"lock"`
	Dir  string `yaml:"dir"`
}

type Config struct {
	Database string   `yaml:"database"`
	Listen   string   `yaml:"listen"`
	TLSCert  string   `yaml:"tls_cert"`
	TLSKey   string   `yaml:"tls_key"`
	Timezone string   `yaml:"timezone"`
	WebDir   string   `yaml:"web_dir"`
	DataDir  string   `yaml:"data_dir"`
	SpoolDir string   `yaml:"spool_dir"`
	Volumes  []Volume `yaml:"volumes"`
	// ExportDir, when set, receives a read-only view of cameras whose export
	// permission is on. Nothing else is shared with other local programs.
	ExportDir    string               `yaml:"export_dir"`
	MinFreeBytes int64                `yaml:"min_free_bytes"`
	WarnUsedPct  int                  `yaml:"warn_used_percent"`
	VisitorHours int                  `yaml:"visitor_retention_hours"`
	LeaseTTL     Duration             `yaml:"job_lease"`
	Processors   map[string]Processor `yaml:"processors"`
	ModelServer  ModelServer          `yaml:"model_server"`
	Embedding    Embedding            `yaml:"embedding"`
	Compute      Compute              `yaml:"compute"`
	Push         Push                 `yaml:"push"`
	Backup       Backup               `yaml:"backup"`
	Cloud        Cloud                `yaml:"cloud"`
	LAN          LAN                  `yaml:"lan"`
	RingControl  RingControl          `yaml:"ring_control"`
	ModelCatalog ModelCatalog         `yaml:"model_catalog"`
	// Path is the file this configuration came from.
	Path          string   `yaml:"-"`
	Identity      Identity `yaml:"identity"`
	EpisodeGap    Duration `yaml:"episode_gap"`
	PresenceStale Duration `yaml:"presence_stale_after"`
}

// Identity holds matching thresholds on cosine similarity. They are
// uncalibrated defaults until measured on an owner-approved corpus.
type Identity struct {
	LikelyFace   float64 `yaml:"likely_face"`
	PossibleFace float64 `yaml:"possible_face"`
	LikelyBody   float64 `yaml:"likely_body"`
	PossibleBody float64 `yaml:"possible_body"`
	Margin       float64 `yaml:"margin"`
	// AutoBody and AutoMargin name a person from clothing and shape without
	// being asked, as "likely". An AutoBody above 1 switches this off.
	AutoBody   float64 `yaml:"auto_body"`
	AutoMargin float64 `yaml:"auto_margin"`
	// BodyHours is how far apart in time two appearances may be compared.
	BodyHours float64 `yaml:"body_hours"`
}

var volumeName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

// Load reads, defaults and validates a configuration file. Unknown keys fail.
func Load(path string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	c := &Config{}
	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	if err := dec.Decode(c); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if v := os.Getenv("HEARTHMIND_DATABASE"); v != "" {
		c.Database = v
	}
	c.Path = path
	c.Defaults()
	return c, c.Validate()
}

// Defaults fills unset values.
func (c *Config) Defaults() {
	def := func(s *string, v string) {
		if *s == "" {
			*s = v
		}
	}
	dur := func(d *Duration, v time.Duration) {
		if *d == 0 {
			*d = Duration(v)
		}
	}
	def(&c.Listen, "127.0.0.1:8490")
	def(&c.Timezone, "UTC")
	def(&c.DataDir, "/var/lib/hearthmind")
	def(&c.SpoolDir, filepath.Join(c.DataDir, "spool"))
	def(&c.Database, filepath.Join(c.DataDir, "db", "hearthmind.db"))
	if len(c.Volumes) == 0 {
		c.Volumes = []Volume{{Name: "hot", Path: filepath.Join(c.DataDir, "volumes", "hot")}}
	}
	if c.MinFreeBytes == 0 {
		c.MinFreeBytes = 5 << 30
	}
	if c.WarnUsedPct == 0 {
		c.WarnUsedPct = 80
	}
	if c.VisitorHours == 0 {
		c.VisitorHours = 72
	}
	dur(&c.LeaseTTL, time.Minute)
	dur(&c.EpisodeGap, 3*time.Minute)
	dur(&c.PresenceStale, 4*time.Hour)
	if c.Embedding.MinSimilarity == 0 {
		c.Embedding.MinSimilarity = 0.65
	}
	def(&c.Push.Contact, "mailto:admin@localhost")
	if len(c.Push.AllowedHosts) == 0 {
		// A leading dot allows subdomains.
		c.Push.AllowedHosts = []string{"fcm.googleapis.com", "updates.push.services.mozilla.com", "web.push.apple.com", ".notify.windows.com"}
	}
	def(&c.Compute.Coordinator, "none")
	def(&c.Backup.At, "03:30")
	if c.Backup.KeepDaily == 0 {
		c.Backup.KeepDaily = 7
	}
	if c.Backup.KeepWeekly == 0 {
		c.Backup.KeepWeekly = 4
	}
	def(&c.Compute.Owner, "hearthmind")
	dur(&c.Compute.MaxHold, 5*time.Minute)
	dur(&c.Compute.Wait, time.Minute)
	dur(&c.Compute.BatchWait, 30*time.Minute)
	if c.Processors == nil {
		c.Processors = map[string]Processor{}
	}
	for _, name := range []string{"probe", "perceive", "transcribe", "identify", "describe"} {
		p := c.Processors[name]
		// perceive and transcribe changed their output contract.
		def(&p.Version, map[string]string{"perceive": "3", "transcribe": "4", "describe": "6"}[name])
		def(&p.Version, "1")
		c.Processors[name] = p
	}
	i := &c.Identity
	for p, v := range map[*float64]float64{&i.LikelyFace: 0.55, &i.PossibleFace: 0.40, &i.LikelyBody: 0.80, &i.PossibleBody: 0.65, &i.Margin: 0.05, &i.AutoBody: 0.80, &i.AutoMargin: 0.1, &i.BodyHours: 6} {
		if *p == 0 {
			*p = v
		}
	}
}

// Validate rejects configurations that would be unsafe or meaningless.
func (c *Config) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if !filepath.IsAbs(c.Database) {
		bad("database must be an absolute path on a local disk")
	}
	if _, err := time.LoadLocation(c.Timezone); err != nil {
		bad("timezone: %v", err)
	}
	host, _, err := net.SplitHostPort(c.Listen)
	if err != nil {
		bad("listen: %v", err)
	} else if !loopback(host) && (c.TLSCert == "" || c.TLSKey == "") {
		bad("listen %s is not loopback: tls_cert and tls_key are required", c.Listen)
	}
	if l := c.LAN; l.Listen != "" {
		if _, _, err := net.SplitHostPort(l.Listen); err != nil || l.TLSCert == "" || l.TLSKey == "" {
			bad("lan needs a listen address, tls_cert and tls_key")
		}
	}
	if u := c.RingControl.URL; u != "" {
		if p, err := url.Parse(u); err != nil || !loopback(p.Hostname()) {
			bad("ring_control.url must be on this machine")
		}
	}
	if _, err := time.Parse("15:04", c.Backup.At); err != nil || len(c.Backup.At) != 5 {
		bad("backup.at must be HH:MM")
	}
	if c.Backup.Dir != "" && (!filepath.IsAbs(c.Backup.Dir) || len(c.Backup.Recipients) == 0) {
		bad("backup: an absolute dir needs at least one age recipient; backups are always encrypted")
	}
	if cl := c.Cloud; cl.URL != "" {
		if u, err := url.Parse(cl.URL); err != nil || u.Scheme != "https" || cl.Model == "" || cl.APIKeyFile == "" {
			bad("cloud needs an https url, a model and api_key_file")
		}
	}
	seen := map[string]bool{}
	for _, v := range c.Volumes {
		if !volumeName.MatchString(v.Name) || seen[v.Name] || !filepath.IsAbs(v.Path) {
			bad("volume %q: unique lower-case name and absolute path required", v.Name)
		}
		seen[v.Name] = true
	}
	for name, u := range map[string]string{"model_server.url": c.ModelServer.URL, "embedding.url": c.Embedding.URL, "compute.url": c.Compute.URL} {
		if u == "" {
			continue
		}
		parsed, err := url.Parse(u)
		if err != nil || !loopback(parsed.Hostname()) {
			bad("%s must be a loopback URL", name)
		}
	}
	if _, _, err := Window(c.ModelServer.DescribeHours); err != nil {
		bad("model_server.describe_hours: %v", err)
	}
	switch c.Compute.Coordinator {
	case "none":
	case "resource-leased":
		if c.Compute.URL == "" || c.Compute.Resources["model_server"] == "" {
			bad("compute: resource-leased needs url and resources.model_server")
		}
	default:
		bad("compute.coordinator must be none or resource-leased")
	}
	return errors.Join(errs...)
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ProcessorHash identifies the semantic configuration of one processor. It
// deliberately excludes secrets, paths and endpoints.
func (c *Config) ProcessorHash(name string) string {
	p := c.Processors[name]
	return Hash(map[string]any{"version": p.Version, "params": p.Params})
}

// Hash is the canonical (sorted-key JSON) SHA-256 of a value.
func Hash(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// Window parses "HH:MM-HH:MM" into minutes of the day. Empty is 0, 0.
func Window(s string) (from, to int, err error) {
	if s == "" {
		return 0, 0, nil
	}
	a, b, ok := strings.Cut(s, "-")
	x, errA := time.Parse("15:04", a)
	y, errB := time.Parse("15:04", b)
	if !ok || errA != nil || errB != nil || a == b {
		return 0, 0, fmt.Errorf("want HH:MM-HH:MM, got %q", s)
	}
	return x.Hour()*60 + x.Minute(), y.Hour()*60 + y.Minute(), nil
}
