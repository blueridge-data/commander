package config

import (
	"strings"
	"testing"
)

func validConfig() Config {
	cfg := Defaults()
	cfg.Logging.Sources = []LogSource{{ID: "mission", Name: "Mission", SystemdUnit: "mission.service", Enabled: true}}
	cfg.Memory.AllowedRegion = []MemoryRegion{{ID: "r", Name: "R", Start: "0x1000", Length: "0x100", Readable: true, Writable: true}}
	return cfg
}

func TestDuplicateSourceIDRejected(t *testing.T) {
	cfg := validConfig()
	cfg.Logging.Sources = append(cfg.Logging.Sources, cfg.Logging.Sources[0])
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "duplicate logging source id") {
		t.Fatalf("err=%v", err)
	}
}

func TestEmptySourcesRejectedUnlessExplicit(t *testing.T) {
	cfg := validConfig()
	cfg.Logging.Sources = nil
	if err := cfg.Validate(); err == nil {
		t.Fatal("empty sources accepted")
	}
	cfg.Logging.AllowEmpty = true
	if err := cfg.Validate(); err != nil {
		t.Fatalf("allow-empty config rejected: %v", err)
	}
}

func TestExampleConfigLoads(t *testing.T) {
	if _, err := Load("../../config/config.example.json"); err != nil {
		t.Fatal(err)
	}
}

func TestSystemPowerValidation(t *testing.T) {
	cfg := validConfig()
	cfg.SystemPower.HelperSocket = "tcp://127.0.0.1:1"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "helper_socket must be absolute") {
		t.Fatalf("err=%v", err)
	}
	cfg = validConfig()
	cfg.SystemPower.RequestTimeout = "0s"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "request_timeout") {
		t.Fatalf("err=%v", err)
	}
}
