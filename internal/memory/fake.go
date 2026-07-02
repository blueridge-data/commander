package memory

import (
	"context"
	"encoding/binary"
	"fmt"
	"sync"
)

// FakeAccessor is an in-memory accessor for development and tests.
type FakeAccessor struct {
	mu      sync.RWMutex
	regions []Region
	data    map[uint64]byte
}

// NewFakeAccessor creates a fake memory accessor.
func NewFakeAccessor(regions []Region) *FakeAccessor {
	f := &FakeAccessor{regions: append([]Region(nil), regions...), data: make(map[uint64]byte)}
	for _, r := range regions {
		limit := r.Length
		if limit > 4096 {
			limit = 4096
		}
		for i := uint64(0); i < limit; i++ {
			f.data[r.Start+i] = byte((r.Start + i) & 0xff)
		}
	}
	return f
}

// Read reads bytes from fake memory.
func (f *FakeAccessor) Read(ctx context.Context, address uint64, length uint64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !RangeAllowed(f.regions, address, length, false) {
		return nil, fmt.Errorf("%w: read not allowed", ErrForbiddenRange)
	}
	out := make([]byte, length)
	f.mu.RLock()
	defer f.mu.RUnlock()
	for i := range out {
		out[i] = f.data[address+uint64(i)]
	}
	return out, nil
}

// ReadValue reads a little-endian value.
func (f *FakeAccessor) ReadValue(ctx context.Context, address uint64, widthBits int) (uint64, error) {
	width, err := WidthBytes(widthBits)
	if err != nil {
		return 0, err
	}
	if address%width != 0 {
		return 0, fmt.Errorf("%w: unaligned value read", ErrInvalidAddress)
	}
	data, err := f.Read(ctx, address, width)
	if err != nil {
		return 0, err
	}
	return bytesToUint(data), nil
}

// WriteValue writes a little-endian value.
func (f *FakeAccessor) WriteValue(ctx context.Context, address uint64, widthBits int, value uint64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	width, err := WidthBytes(widthBits)
	if err != nil {
		return err
	}
	if address%width != 0 {
		return fmt.Errorf("%w: unaligned value write", ErrInvalidAddress)
	}
	if !RangeAllowed(f.regions, address, width, true) {
		return fmt.Errorf("%w: write not allowed", ErrForbiddenRange)
	}
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], value)
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := uint64(0); i < width; i++ {
		f.data[address+i] = buf[i]
	}
	return nil
}

func bytesToUint(data []byte) uint64 {
	var buf [8]byte
	copy(buf[:], data)
	return binary.LittleEndian.Uint64(buf[:])
}
