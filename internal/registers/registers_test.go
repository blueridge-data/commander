package registers

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"host-control/internal/memory"
)

func catalog(t *testing.T) Catalog {
	t.Helper()
	var c Catalog
	if err := json.Unmarshal([]byte(`{
		"schema_version": 1,
		"defaults": {"width_bits": 32, "display": "hex"},
		"peripherals": [
			{
				"id": "receiver",
				"name": "Receiver",
				"regions": [
					{
						"id": "control",
						"name": "Control Registers",
						"base_address": "0x1000",
						"size": "0x100",
						"registers": [
							{"name": "STATUS", "offset": "0x0000"},
							{"name": "SAMPLE_COUNT", "offset": "0x0008", "width_bits": 64, "description": "Total samples"}
						]
					}
				],
				"sub_peripherals": [
					{
						"id": "channel_0",
						"name": "Channel 0",
						"regions": [
							{
								"id": "channel_registers",
								"name": "Channel Registers",
								"base_address": "0x2000",
								"size": "0x100",
								"registers": [
									{"name": "STATE", "offset": "0x0000"},
									{"id": "power", "name": "POWER_LEVEL", "offset": "0x0004", "display": "decimal"}
								]
							}
						]
					}
				]
			}
		]
	}`), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCatalogResolveDefaultsNestedPaths(t *testing.T) {
	resolved, err := Resolve(catalog(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved.Registers) != 4 {
		t.Fatalf("register count=%d", len(resolved.Registers))
	}
	got := resolved.Registers[0]
	if got.Path != "receiver.control.status" || got.WidthBits != 32 || got.Display != "hex" || got.Address != "0x00001000" {
		t.Fatalf("bad default register: %+v", got)
	}
	got = resolved.Registers[1]
	if got.Path != "receiver.control.sample_count" || got.WidthBits != 64 {
		t.Fatalf("bad width override: %+v", got)
	}
	got = resolved.Registers[3]
	if got.Path != "receiver.channel_0.channel_registers.power" || got.Display != "decimal" {
		t.Fatalf("bad nested register: %+v", got)
	}
}

func TestCatalogValidationFailures(t *testing.T) {
	tests := []struct {
		name string
		edit func(*Catalog)
		want string
	}{
		{"duplicate sibling peripheral", func(c *Catalog) { c.Peripherals = append(c.Peripherals, c.Peripherals[0]) }, "duplicate sibling peripheral"},
		{"duplicate region", func(c *Catalog) {
			c.Peripherals[0].Regions = append(c.Peripherals[0].Regions, c.Peripherals[0].Regions[0])
		}, "duplicate region"},
		{"duplicate register", func(c *Catalog) {
			c.Peripherals[0].Regions[0].Registers = append(c.Peripherals[0].Regions[0].Registers, c.Peripherals[0].Regions[0].Registers[0])
		}, "duplicate register"},
		{"region overflow", func(c *Catalog) {
			c.Peripherals[0].Regions[0].BaseAddress = HexUint64(^uint64(0))
			c.Peripherals[0].Regions[0].Size = 2
		}, "region end address overflows"},
		{"register outside", func(c *Catalog) { c.Peripherals[0].Regions[0].Registers[0].Offset = HexUint64(0x100) }, "outside region size"},
		{"register alignment", func(c *Catalog) { c.Peripherals[0].Regions[0].Registers[0].Offset = HexUint64(1) }, "not aligned"},
		{"bad width", func(c *Catalog) { c.Peripherals[0].Regions[0].Registers[0].WidthBits = 24 }, "width_bits"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := catalog(t)
			tc.edit(&c)
			_, err := Resolve(c)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err=%v want %q", err, tc.want)
			}
		})
	}
}

func TestHexUint64RequiresHexString(t *testing.T) {
	var h HexUint64
	if err := json.Unmarshal([]byte(`"0x10"`), &h); err != nil || h != 16 {
		t.Fatalf("h=%d err=%v", h, err)
	}
	if err := json.Unmarshal([]byte(`16`), &h); err == nil {
		t.Fatal("numeric JSON accepted")
	}
	if err := json.Unmarshal([]byte(`"16"`), &h); err == nil {
		t.Fatal("decimal string accepted")
	}
}

func TestFormatValueFixedWidth(t *testing.T) {
	tests := map[int]string{8: "0x01", 16: "0x0001", 32: "0x00000001", 64: "0x0000000000000001"}
	for width, want := range tests {
		if got := FormatValue(1, width); got != want {
			t.Fatalf("width %d got %s want %s", width, got, want)
		}
	}
}

func TestReadConfiguredRegisterAndRegion(t *testing.T) {
	mem := memory.NewFakeAccessor([]memory.Region{{ID: "r", Name: "R", Start: 0x1000, Length: 0x2000, Readable: true, Writable: true}})
	if err := mem.WriteValue(context.Background(), 0x1000, 32, 1); err != nil {
		t.Fatal(err)
	}
	if err := mem.WriteValue(context.Background(), 0x1008, 64, 2); err != nil {
		t.Fatal(err)
	}
	s, err := NewService(catalog(t), mem)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := s.ReadRegister(context.Background(), "receiver.control.status")
	if err != nil {
		t.Fatal(err)
	}
	if reg.Value != "0x00000001" || reg.Address != "0x00001000" {
		t.Fatalf("bad register response: %+v", reg)
	}
	regs, err := s.ReadRegion(context.Background(), "receiver.control")
	if err != nil {
		t.Fatal(err)
	}
	if len(regs) != 2 {
		t.Fatalf("region register count=%d", len(regs))
	}
	if _, err := s.ReadRegister(context.Background(), "receiver.control.missing"); err == nil {
		t.Fatal("unknown register accepted")
	}
}
