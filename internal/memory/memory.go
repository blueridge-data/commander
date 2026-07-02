package memory

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

var (
	ErrInvalidAddress = errors.New("invalid_address")
	ErrForbiddenRange = errors.New("forbidden_range")
	ErrInvalidWidth   = errors.New("invalid_width")
)

// Region is a validated memory allowlist entry.
type Region struct {
	ID       string
	Name     string
	Start    uint64
	Length   uint64
	Readable bool
	Writable bool
}

// Accessor reads and writes memory-like address spaces.
type Accessor interface {
	Read(ctx context.Context, address uint64, length uint64) ([]byte, error)
	ReadValue(ctx context.Context, address uint64, widthBits int) (uint64, error)
	WriteValue(ctx context.Context, address uint64, widthBits int, value uint64) error
}

// ParseUint parses decimal or 0x-prefixed unsigned 64-bit values.
func ParseUint(s string) (uint64, error) {
	if strings.TrimSpace(s) != s || s == "" {
		return 0, fmt.Errorf("%w: %q", ErrInvalidAddress, s)
	}
	base := 10
	raw := s
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		base = 16
		raw = s[2:]
		if raw == "" {
			return 0, fmt.Errorf("%w: %q", ErrInvalidAddress, s)
		}
	}
	v, err := strconv.ParseUint(raw, base, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: %q", ErrInvalidAddress, s)
	}
	return v, nil
}

// FormatHex returns a canonical hex string for API values.
func FormatHex(v uint64) string {
	return fmt.Sprintf("0x%016x", v)
}

// ValidateWidth checks supported access widths.
func ValidateWidth(widthBits int) error {
	switch widthBits {
	case 8, 16, 32, 64:
		return nil
	default:
		return fmt.Errorf("%w: width must be 8, 16, 32, or 64", ErrInvalidWidth)
	}
}

// WidthBytes returns the number of bytes for a supported width.
func WidthBytes(widthBits int) (uint64, error) {
	if err := ValidateWidth(widthBits); err != nil {
		return 0, err
	}
	return uint64(widthBits / 8), nil
}

// CheckRange validates an inclusive range against max length and region rules.
func CheckRange(regions []Region, start, end uint64, widthBits int, maxBytes uint64, write bool) (uint64, error) {
	if end < start {
		return 0, fmt.Errorf("%w: start is greater than end", ErrInvalidAddress)
	}
	widthBytes, err := WidthBytes(widthBits)
	if err != nil {
		return 0, err
	}
	if start%widthBytes != 0 {
		return 0, fmt.Errorf("%w: start address is not aligned to %d bits", ErrInvalidAddress, widthBits)
	}
	length := end - start + 1
	if length == 0 {
		return 0, fmt.Errorf("%w: address arithmetic overflow", ErrInvalidAddress)
	}
	if length%widthBytes != 0 {
		return 0, fmt.Errorf("%w: length is not compatible with %d-bit width", ErrInvalidAddress, widthBits)
	}
	if length > maxBytes {
		return 0, fmt.Errorf("%w: requested length exceeds maximum", ErrInvalidAddress)
	}
	if !RangeAllowed(regions, start, length, write) {
		return 0, fmt.Errorf("%w: range is outside allowed regions", ErrForbiddenRange)
	}
	return length, nil
}

// RangeAllowed reports whether a range is fully contained in one allowed region.
func RangeAllowed(regions []Region, start, length uint64, write bool) bool {
	if length == 0 {
		return false
	}
	end, overflow := addOverflow(start, length-1)
	if overflow {
		return false
	}
	for _, r := range regions {
		if write && !r.Writable {
			continue
		}
		if !write && !r.Readable {
			continue
		}
		rEnd, overflow := addOverflow(r.Start, r.Length-1)
		if r.Length == 0 || overflow {
			continue
		}
		if start >= r.Start && end <= rEnd {
			return true
		}
	}
	return false
}

func addOverflow(a, b uint64) (uint64, bool) {
	c := a + b
	return c, c < a
}

// Hexdump formats bytes deterministically in 16-byte rows.
func Hexdump(start uint64, data []byte) (string, []string) {
	lines := make([]string, 0, (len(data)+15)/16)
	for off := 0; off < len(data); off += 16 {
		end := off + 16
		if end > len(data) {
			end = len(data)
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%08x:", start+uint64(off))
		for _, v := range data[off:end] {
			fmt.Fprintf(&b, " %02x", v)
		}
		lines = append(lines, b.String())
	}
	return strings.Join(lines, "\n"), lines
}
