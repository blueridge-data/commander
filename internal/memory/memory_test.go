package memory

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func testRegions() []Region {
	return []Region{
		{ID: "a", Name: "A", Start: 0x1000, Length: 0x100, Readable: true, Writable: true},
		{ID: "b", Name: "B", Start: 0x2000, Length: 0x100, Readable: true, Writable: false},
	}
}

func TestParseUint(t *testing.T) {
	tests := map[string]uint64{"0x10": 16, "16": 16, "0Xff": 255}
	for in, want := range tests {
		got, err := ParseUint(in)
		if err != nil || got != want {
			t.Fatalf("ParseUint(%q)=%d,%v want %d,nil", in, got, err, want)
		}
	}
	for _, in := range []string{"", " 0x1", "0x", "-1", "0xgg"} {
		if _, err := ParseUint(in); err == nil {
			t.Fatalf("ParseUint(%q) succeeded", in)
		}
	}
}

func TestRangeValidation(t *testing.T) {
	if _, err := CheckRange(testRegions(), 0x1000, 0x100f, 32, 16, false); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name       string
		start, end uint64
		width      int
		max        uint64
		want       error
	}{
		{"overflow-order", 0x1010, 0x1000, 32, 64, ErrInvalidAddress},
		{"cross-region", 0x10f0, 0x200f, 32, 0x2000, ErrForbiddenRange},
		{"unaligned", 0x1001, 0x1004, 32, 64, ErrInvalidAddress},
		{"too-large", 0x1000, 0x101f, 32, 16, ErrInvalidAddress},
		{"bad-width", 0x1000, 0x100f, 24, 64, ErrInvalidWidth},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := CheckRange(testRegions(), tc.start, tc.end, tc.width, tc.max, false)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err=%v want %v", err, tc.want)
			}
		})
	}
}

func TestRangeArithmeticOverflow(t *testing.T) {
	if RangeAllowed(testRegions(), ^uint64(0)-1, 4, false) {
		t.Fatal("overflowing range allowed")
	}
}

func TestHexdump(t *testing.T) {
	dump, lines := Hexdump(0x80000000, []byte{0x34, 0x12, 0, 0, 0x78})
	want := "80000000: 34 12 00 00 78"
	if dump != want || len(lines) != 1 || lines[0] != want {
		t.Fatalf("dump=%q lines=%v", dump, lines)
	}
}

func TestFakeReadWrite(t *testing.T) {
	f := NewFakeAccessor(testRegions())
	if err := f.WriteValue(context.Background(), 0x1000, 32, 0x12345678); err != nil {
		t.Fatal(err)
	}
	v, err := f.ReadValue(context.Background(), 0x1000, 32)
	if err != nil {
		t.Fatal(err)
	}
	if v != 0x12345678 {
		t.Fatalf("value=%x", v)
	}
	if _, err := f.Read(context.Background(), 0x3000, 4); !strings.Contains(err.Error(), "read not allowed") {
		t.Fatalf("unexpected err %v", err)
	}
}
