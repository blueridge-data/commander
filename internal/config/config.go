package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"host-control/internal/registers"
)

const (
	DefaultListenAddress = "0.0.0.0:8080"
	DefaultRecentLines   = 500
	DefaultSubBuffer     = 256
	DefaultMaxDumpBytes  = 4096
	DefaultMaxEntryBytes = 1024 * 1024
)

// Config is the JSON application configuration.
type Config struct {
	HTTP            HTTPConfig        `json:"http"`
	Logging         LoggingConfig     `json:"logging"`
	Memory          MemoryConfig      `json:"memory"`
	RegisterCatalog registers.Catalog `json:"register_catalog"`
	SystemPower     SystemPowerConfig `json:"system_power"`
}

// HTTPConfig controls the HTTP listener.
type HTTPConfig struct {
	ListenAddress string `json:"listen_address"`
}

// LoggingConfig controls read-only journal log ingestion.
type LoggingConfig struct {
	RecentLines      int         `json:"recent_lines"`
	SubscriberBuffer int         `json:"subscriber_buffer"`
	MaxEntryBytes    int         `json:"max_entry_bytes"`
	AllowEmpty       bool        `json:"allow_empty_sources"`
	Sources          []LogSource `json:"sources"`
}

// LogSource is a configured journald source.
type LogSource struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	SystemdUnit string `json:"systemd_unit"`
	Enabled     bool   `json:"enabled"`
}

// MemoryConfig controls memory access.
type MemoryConfig struct {
	Backend       string         `json:"backend"`
	DevMemPath    string         `json:"devmem_path"`
	MaxDump       uint64         `json:"max_dump_bytes"`
	AllowedRegion []MemoryRegion `json:"allowed_regions"`
}

// MemoryRegion is an allowlisted physical address range.
type MemoryRegion struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Start    string `json:"start"`
	Length   string `json:"length"`
	Readable bool   `json:"readable"`
	Writable bool   `json:"writable"`
}

// SystemPowerConfig controls optional host power controls.
type SystemPowerConfig struct {
	Enabled        bool   `json:"enabled"`
	HelperSocket   string `json:"helper_socket"`
	RequestTimeout string `json:"request_timeout"`
}

// Defaults returns a valid baseline configuration.
func Defaults() Config {
	return Config{
		HTTP: HTTPConfig{ListenAddress: DefaultListenAddress},
		Logging: LoggingConfig{
			RecentLines:      DefaultRecentLines,
			SubscriberBuffer: DefaultSubBuffer,
			MaxEntryBytes:    DefaultMaxEntryBytes,
		},
		Memory: MemoryConfig{
			Backend:    "fake",
			DevMemPath: "/dev/mem",
			MaxDump:    DefaultMaxDumpBytes,
		},
		RegisterCatalog: registers.Catalog{
			SchemaVersion: 1,
			Defaults: registers.Defaults{
				WidthBits: 32,
				Display:   "hex",
			},
		},
		SystemPower: SystemPowerConfig{
			Enabled:        false,
			HelperSocket:   "/run/host-control/power.sock",
			RequestTimeout: "3s",
		},
	}
}

// Load reads, overlays defaults, and validates a configuration file.
func Load(path string) (Config, error) {
	cfg := Defaults()
	if path != "" {
		f, err := os.Open(path)
		if err != nil {
			return cfg, fmt.Errorf("open config: %w", err)
		}
		defer f.Close()
		dec := json.NewDecoder(f)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil {
			return cfg, fmt.Errorf("decode config: %w", err)
		}
	}
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// Validate checks the complete configuration.
func (c Config) Validate() error {
	if c.HTTP.ListenAddress == "" {
		return errors.New("http.listen_address is required")
	}
	if c.Logging.RecentLines <= 0 || c.Logging.RecentLines > 100000 {
		return errors.New("logging.recent_lines must be between 1 and 100000")
	}
	if c.Logging.SubscriberBuffer <= 0 || c.Logging.SubscriberBuffer > 10000 {
		return errors.New("logging.subscriber_buffer must be between 1 and 10000")
	}
	if c.Logging.MaxEntryBytes <= 0 || c.Logging.MaxEntryBytes > 16*1024*1024 {
		return errors.New("logging.max_entry_bytes must be between 1 and 16777216")
	}
	enabled := 0
	sourceIDs := map[string]bool{}
	for _, s := range c.Logging.Sources {
		if s.ID == "" {
			return errors.New("logging source id is required")
		}
		if sourceIDs[s.ID] {
			return fmt.Errorf("duplicate logging source id %q", s.ID)
		}
		sourceIDs[s.ID] = true
		if s.Name == "" {
			return fmt.Errorf("logging source %s name is required", s.ID)
		}
		if s.SystemdUnit == "" {
			return fmt.Errorf("logging source %s systemd_unit is required", s.ID)
		}
		if s.Enabled {
			enabled++
		}
	}
	if enabled == 0 && !c.Logging.AllowEmpty {
		return errors.New("at least one enabled logging source is required")
	}
	if c.Memory.MaxDump == 0 {
		return errors.New("memory.max_dump_bytes must be positive")
	}
	if c.Memory.Backend == "" {
		return errors.New("memory.backend is required")
	}
	if c.Memory.Backend != "fake" && c.Memory.Backend != "devmem" {
		return fmt.Errorf("memory.backend must be fake or devmem")
	}
	if c.Memory.DevMemPath == "" {
		return errors.New("memory.devmem_path is required")
	}
	ids := map[string]bool{}
	for _, r := range c.Memory.AllowedRegion {
		if r.ID == "" || r.Name == "" {
			return errors.New("memory regions require id and name")
		}
		if ids["mem:"+r.ID] {
			return fmt.Errorf("duplicate memory region id %q", r.ID)
		}
		ids["mem:"+r.ID] = true
	}
	if _, err := registers.Resolve(c.RegisterCatalog); err != nil {
		return fmt.Errorf("register_catalog: %w", err)
	}
	if err := c.SystemPower.Validate(); err != nil {
		return err
	}
	return nil
}

// Timeout parses the configured system power request timeout.
func (c SystemPowerConfig) Timeout() (time.Duration, error) {
	if c.RequestTimeout == "" {
		return 3 * time.Second, nil
	}
	return time.ParseDuration(c.RequestTimeout)
}

// Validate checks system power settings.
func (c SystemPowerConfig) Validate() error {
	if c.HelperSocket == "" {
		return errors.New("system_power.helper_socket is required")
	}
	if !filepath.IsAbs(c.HelperSocket) {
		return errors.New("system_power.helper_socket must be absolute")
	}
	timeout, err := c.Timeout()
	if err != nil {
		return fmt.Errorf("system_power.request_timeout: %w", err)
	}
	if timeout <= 0 || timeout > 30*time.Second {
		return errors.New("system_power.request_timeout must be positive and at most 30s")
	}
	return nil
}
