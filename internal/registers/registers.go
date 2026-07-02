package registers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const maxPeripheralDepth = 8

// Reader is the read-only memory interface required by the register catalog.
type Reader interface {
	ReadValue(ctx context.Context, address uint64, widthBits int) (uint64, error)
}

// HexUint64 is a JSON hexadecimal uint64 value.
type HexUint64 uint64

// UnmarshalJSON parses a quoted hexadecimal or decimal uint64 value.
func (h *HexUint64) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("must be a string: %w", err)
	}
	v, err := parseUint(s)
	if err != nil {
		return err
	}
	*h = HexUint64(v)
	return nil
}

// MarshalJSON writes a canonical hexadecimal string.
func (h HexUint64) MarshalJSON() ([]byte, error) {
	return json.Marshal(formatAddress(uint64(h)))
}

// Catalog is the versioned register catalog configuration.
type Catalog struct {
	SchemaVersion int          `json:"schema_version"`
	Defaults      Defaults     `json:"defaults"`
	Peripherals   []Peripheral `json:"peripherals"`
}

// Defaults are applied to registers that omit width or display.
type Defaults struct {
	WidthBits int    `json:"width_bits"`
	Display   string `json:"display"`
}

// Peripheral organizes regions and nested sub-peripherals.
type Peripheral struct {
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	Description    string       `json:"description,omitempty"`
	Regions        []Region     `json:"regions,omitempty"`
	SubPeripherals []Peripheral `json:"sub_peripherals,omitempty"`
}

// Region describes one independent memory region.
type Region struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Description string     `json:"description,omitempty"`
	BaseAddress HexUint64  `json:"base_address"`
	Size        HexUint64  `json:"size"`
	Registers   []Register `json:"registers,omitempty"`
}

// Register describes one read-only catalog register.
type Register struct {
	ID          string    `json:"id,omitempty"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Offset      HexUint64 `json:"offset"`
	WidthBits   int       `json:"width_bits,omitempty"`
	Display     string    `json:"display,omitempty"`
}

// ResolvedCatalog is the validated runtime catalog.
type ResolvedCatalog struct {
	Peripherals []ResolvedPeripheral `json:"peripherals"`
	Registers   []ResolvedRegister   `json:"registers"`
}

// ResolvedPeripheral is a display-ready peripheral node.
type ResolvedPeripheral struct {
	ID             string               `json:"id"`
	Name           string               `json:"name"`
	Description    string               `json:"description,omitempty"`
	Path           string               `json:"path"`
	Regions        []ResolvedRegion     `json:"regions,omitempty"`
	SubPeripherals []ResolvedPeripheral `json:"sub_peripherals,omitempty"`
}

// ResolvedRegion is a validated region with resolved register metadata.
type ResolvedRegion struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Description string             `json:"description,omitempty"`
	Path        string             `json:"path"`
	BaseAddress string             `json:"base_address"`
	Size        string             `json:"size"`
	Registers   []ResolvedRegister `json:"registers,omitempty"`
}

// ResolvedRegister contains resolved address metadata for a register.
type ResolvedRegister struct {
	Path           string `json:"path"`
	PeripheralPath string `json:"peripheral_path"`
	RegionPath     string `json:"region_path"`
	RegionID       string `json:"region_id"`
	RegionName     string `json:"region_name"`
	ID             string `json:"id"`
	Name           string `json:"name"`
	Description    string `json:"description,omitempty"`
	BaseAddress    string `json:"base_address"`
	Offset         string `json:"offset"`
	Address        string `json:"address"`
	WidthBits      int    `json:"width_bits"`
	Display        string `json:"display"`

	address uint64
}

// RegisterValue is a resolved register plus its current value or read error.
type RegisterValue struct {
	ResolvedRegister
	Value       string `json:"value,omitempty"`
	ReadError   string `json:"read_error,omitempty"`
	LastUpdated string `json:"last_updated,omitempty"`
}

// Service reads configured registers from memory.
type Service struct {
	reader    Reader
	catalog   ResolvedCatalog
	registers map[string]ResolvedRegister
	regions   map[string][]ResolvedRegister
}

// NewService validates and resolves a catalog.
func NewService(catalog Catalog, reader Reader) (*Service, error) {
	resolved, err := Resolve(catalog)
	if err != nil {
		return nil, err
	}
	s := &Service{
		reader:    reader,
		catalog:   resolved,
		registers: make(map[string]ResolvedRegister, len(resolved.Registers)),
		regions:   make(map[string][]ResolvedRegister),
	}
	for _, reg := range resolved.Registers {
		s.registers[reg.Path] = reg
		s.regions[reg.RegionPath] = append(s.regions[reg.RegionPath], reg)
	}
	return s, nil
}

// Catalog returns the resolved catalog metadata without reading values.
func (s *Service) Catalog() ResolvedCatalog {
	return s.catalog
}

// ReadRegister reads one configured register by canonical path.
func (s *Service) ReadRegister(ctx context.Context, path string) (RegisterValue, error) {
	reg, ok := s.registers[path]
	if !ok {
		return RegisterValue{}, errors.New("register not found")
	}
	return s.read(ctx, reg), nil
}

// ReadAll reads all configured registers.
func (s *Service) ReadAll(ctx context.Context) []RegisterValue {
	out := make([]RegisterValue, 0, len(s.catalog.Registers))
	for _, reg := range s.catalog.Registers {
		out = append(out, s.read(ctx, reg))
	}
	return out
}

// ReadRegion reads all registers in one configured region path.
func (s *Service) ReadRegion(ctx context.Context, path string) ([]RegisterValue, error) {
	regs, ok := s.regions[path]
	if !ok {
		return nil, errors.New("region not found")
	}
	out := make([]RegisterValue, 0, len(regs))
	for _, reg := range regs {
		out = append(out, s.read(ctx, reg))
	}
	return out, nil
}

func (s *Service) read(ctx context.Context, reg ResolvedRegister) RegisterValue {
	out := RegisterValue{ResolvedRegister: reg}
	v, err := s.reader.ReadValue(ctx, reg.address, reg.WidthBits)
	if err != nil {
		out.ReadError = err.Error()
		return out
	}
	out.Value = FormatValue(v, reg.WidthBits)
	return out
}

// Resolve validates and resolves a catalog.
func Resolve(c Catalog) (ResolvedCatalog, error) {
	if c.SchemaVersion != 1 {
		return ResolvedCatalog{}, fmt.Errorf("unsupported register catalog schema_version %d", c.SchemaVersion)
	}
	if c.Defaults.WidthBits == 0 {
		c.Defaults.WidthBits = 32
	}
	if err := validateWidth(c.Defaults.WidthBits); err != nil {
		return ResolvedCatalog{}, fmt.Errorf("defaults.width_bits: %w", err)
	}
	if c.Defaults.Display == "" {
		c.Defaults.Display = "hex"
	}
	if !validDisplay(c.Defaults.Display) {
		return ResolvedCatalog{}, fmt.Errorf("defaults.display: unsupported display %q", c.Defaults.Display)
	}
	resolver := catalogResolver{defaults: c.Defaults, paths: map[string]bool{}}
	peripherals, err := resolver.resolvePeripherals(c.Peripherals, nil, 0)
	if err != nil {
		return ResolvedCatalog{}, err
	}
	return ResolvedCatalog{Peripherals: peripherals, Registers: resolver.registers}, nil
}

type catalogResolver struct {
	defaults  Defaults
	paths     map[string]bool
	registers []ResolvedRegister
}

func (r *catalogResolver) resolvePeripherals(items []Peripheral, parent []string, depth int) ([]ResolvedPeripheral, error) {
	if depth > maxPeripheralDepth {
		return nil, fmt.Errorf("%s: peripheral nesting depth exceeds %d", strings.Join(parent, "/"), maxPeripheralDepth)
	}
	ids := map[string]bool{}
	out := make([]ResolvedPeripheral, 0, len(items))
	for _, p := range items {
		if p.ID == "" || p.Name == "" {
			return nil, fmt.Errorf("%s: peripheral id and name are required", strings.Join(parent, "/"))
		}
		if ids[p.ID] {
			return nil, fmt.Errorf("%s: duplicate sibling peripheral id %q", strings.Join(parent, "/"), p.ID)
		}
		ids[p.ID] = true
		peripheralPathParts := append(append([]string(nil), parent...), p.ID)
		peripheralPath := strings.Join(peripheralPathParts, ".")
		regions, err := r.resolveRegions(p.Regions, peripheralPathParts, peripheralPath)
		if err != nil {
			return nil, err
		}
		children, err := r.resolvePeripherals(p.SubPeripherals, peripheralPathParts, depth+1)
		if err != nil {
			return nil, err
		}
		out = append(out, ResolvedPeripheral{
			ID: p.ID, Name: p.Name, Description: p.Description, Path: peripheralPath,
			Regions: regions, SubPeripherals: children,
		})
	}
	return out, nil
}

func (r *catalogResolver) resolveRegions(items []Region, peripheralParts []string, peripheralPath string) ([]ResolvedRegion, error) {
	ids := map[string]bool{}
	out := make([]ResolvedRegion, 0, len(items))
	for _, region := range items {
		location := strings.Join(append(append([]string(nil), peripheralParts...), region.ID), "/")
		if region.ID == "" || region.Name == "" {
			return nil, fmt.Errorf("%s: region id and name are required", strings.Join(peripheralParts, "/"))
		}
		if ids[region.ID] {
			return nil, fmt.Errorf("%s: duplicate region id %q", strings.Join(peripheralParts, "/"), region.ID)
		}
		ids[region.ID] = true
		base := uint64(region.BaseAddress)
		size := uint64(region.Size)
		if size == 0 {
			return nil, fmt.Errorf("%s: region size must be greater than zero", location)
		}
		end, overflow := addOverflow(base, size-1)
		if overflow || end < base {
			return nil, fmt.Errorf("%s: region end address overflows", location)
		}
		regionPath := peripheralPath + "." + region.ID
		registers, err := r.resolveRegisters(region.Registers, location, peripheralPath, regionPath, region, base, size)
		if err != nil {
			return nil, err
		}
		out = append(out, ResolvedRegion{
			ID: region.ID, Name: region.Name, Description: region.Description, Path: regionPath,
			BaseAddress: formatAddress(base), Size: formatOffset(size), Registers: registers,
		})
	}
	return out, nil
}

func (r *catalogResolver) resolveRegisters(items []Register, location, peripheralPath, regionPath string, region Region, base, size uint64) ([]ResolvedRegister, error) {
	ids := map[string]bool{}
	names := map[string]bool{}
	out := make([]ResolvedRegister, 0, len(items))
	for _, reg := range items {
		if reg.Name == "" {
			return nil, fmt.Errorf("%s: register name is required", location)
		}
		regID := reg.ID
		if regID == "" {
			regID = normalizeID(reg.Name)
		}
		regLocation := location + "/" + reg.Name
		if ids[regID] {
			return nil, fmt.Errorf("%s: duplicate register id %q", regLocation, regID)
		}
		if names[reg.Name] {
			return nil, fmt.Errorf("%s: duplicate register name %q", regLocation, reg.Name)
		}
		ids[regID], names[reg.Name] = true, true
		width := reg.WidthBits
		if width == 0 {
			width = r.defaults.WidthBits
		}
		if err := validateWidth(width); err != nil {
			return nil, fmt.Errorf("%s: %w", regLocation, err)
		}
		display := reg.Display
		if display == "" {
			display = r.defaults.Display
		}
		if !validDisplay(display) {
			return nil, fmt.Errorf("%s: unsupported display %q", regLocation, display)
		}
		offset := uint64(reg.Offset)
		widthBytes := uint64(width / 8)
		if offset%widthBytes != 0 {
			return nil, fmt.Errorf("%s: offset %s is not aligned to %d bits", regLocation, formatOffset(offset), width)
		}
		address, overflow := addOverflow(base, offset)
		if overflow {
			return nil, fmt.Errorf("%s: register address overflows", regLocation)
		}
		endOffset, overflow := addOverflow(offset, widthBytes-1)
		if overflow || endOffset >= size {
			return nil, fmt.Errorf("%s: offset %s is outside region size %s", regLocation, formatOffset(offset), formatOffset(size))
		}
		path := regionPath + "." + regID
		if r.paths[path] {
			return nil, fmt.Errorf("%s: duplicate canonical register path %q", regLocation, path)
		}
		r.paths[path] = true
		resolved := ResolvedRegister{
			Path: path, PeripheralPath: peripheralPath, RegionPath: regionPath,
			RegionID: region.ID, RegionName: region.Name, ID: regID, Name: reg.Name,
			Description: reg.Description, BaseAddress: formatAddress(base), Offset: formatOffset(offset),
			Address: formatAddress(address), WidthBits: width, Display: display, address: address,
		}
		out = append(out, resolved)
		r.registers = append(r.registers, resolved)
	}
	return out, nil
}

// FormatValue formats a register value at the fixed width for its register.
func FormatValue(value uint64, widthBits int) string {
	switch widthBits {
	case 8:
		return fmt.Sprintf("0x%02x", value&0xff)
	case 16:
		return fmt.Sprintf("0x%04x", value&0xffff)
	case 32:
		return fmt.Sprintf("0x%08x", value&0xffffffff)
	default:
		return fmt.Sprintf("0x%016x", value)
	}
}

func validateWidth(width int) error {
	if !slices.Contains([]int{8, 16, 32, 64}, width) {
		return fmt.Errorf("width_bits must be 8, 16, 32, or 64")
	}
	return nil
}

func validDisplay(display string) bool {
	return display == "hex" || display == "decimal"
}

var nonID = regexp.MustCompile(`[^a-z0-9]+`)

func normalizeID(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = nonID.ReplaceAllString(s, "_")
	s = strings.Trim(s, "_")
	if s == "" {
		return "register"
	}
	return s
}

func formatAddress(v uint64) string {
	if v <= 0xffffffff {
		return fmt.Sprintf("0x%08x", v)
	}
	return fmt.Sprintf("0x%016x", v)
}

func formatOffset(v uint64) string {
	if v <= 0xffffffff {
		return fmt.Sprintf("0x%08x", v)
	}
	return fmt.Sprintf("0x%016x", v)
}

func addOverflow(a, b uint64) (uint64, bool) {
	c := a + b
	return c, c < a
}

func parseUint(s string) (uint64, error) {
	if strings.TrimSpace(s) != s || s == "" {
		return 0, fmt.Errorf("invalid unsigned value %q", s)
	}
	if !strings.HasPrefix(s, "0x") && !strings.HasPrefix(s, "0X") {
		return 0, fmt.Errorf("catalog values must be hexadecimal strings: %q", s)
	}
	raw := s[2:]
	if raw == "" {
		return 0, fmt.Errorf("invalid unsigned value %q", s)
	}
	v, err := strconv.ParseUint(raw, 16, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid unsigned value %q", s)
	}
	return v, nil
}
