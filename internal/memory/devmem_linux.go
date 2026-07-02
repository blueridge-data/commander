//go:build linux

package memory

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"sync"
	"syscall"
)

// DevMemAccessor maps configured /dev/mem ranges for direct physical-memory access.
type DevMemAccessor struct {
	mu      sync.Mutex
	path    string
	regions []Region
}

// NewDevMemAccessor creates a Linux /dev/mem accessor.
func NewDevMemAccessor(path string, regions []Region) (*DevMemAccessor, error) {
	if path == "" {
		return nil, fmt.Errorf("devmem path is required")
	}
	return &DevMemAccessor{path: path, regions: append([]Region(nil), regions...)}, nil
}

// Read reads bytes from /dev/mem using a page-aligned mapping.
func (d *DevMemAccessor) Read(ctx context.Context, address uint64, length uint64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !RangeAllowed(d.regions, address, length, false) {
		return nil, fmt.Errorf("%w: read not allowed", ErrForbiddenRange)
	}
	return d.withMapping(address, length, false, func(b []byte) ([]byte, error) {
		out := make([]byte, length)
		copy(out, b)
		return out, nil
	})
}

// ReadValue reads a little-endian value.
func (d *DevMemAccessor) ReadValue(ctx context.Context, address uint64, widthBits int) (uint64, error) {
	width, err := WidthBytes(widthBits)
	if err != nil {
		return 0, err
	}
	if address%width != 0 {
		return 0, fmt.Errorf("%w: unaligned value read", ErrInvalidAddress)
	}
	data, err := d.Read(ctx, address, width)
	if err != nil {
		return 0, err
	}
	return bytesToUint(data), nil
}

// WriteValue writes a little-endian value.
func (d *DevMemAccessor) WriteValue(ctx context.Context, address uint64, widthBits int, value uint64) error {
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
	if !RangeAllowed(d.regions, address, width, true) {
		return fmt.Errorf("%w: write not allowed", ErrForbiddenRange)
	}
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], value)
	_, err = d.withMapping(address, width, true, func(b []byte) ([]byte, error) {
		copy(b, buf[:width])
		return nil, nil
	})
	return err
}

func (d *DevMemAccessor) withMapping(address, length uint64, write bool, fn func([]byte) ([]byte, error)) ([]byte, error) {
	if length > uint64(^uint(0)>>1) {
		return nil, fmt.Errorf("%w: mapping too large", ErrInvalidAddress)
	}
	pageSize := uint64(os.Getpagesize())
	pageBase := address & ^(pageSize - 1)
	offset := address - pageBase
	mapLen := offset + length
	if mapLen < offset || mapLen > uint64(^uint(0)>>1) {
		return nil, fmt.Errorf("%w: mapping length overflow", ErrInvalidAddress)
	}
	prot := syscall.PROT_READ
	flag := os.O_RDONLY
	if write {
		prot |= syscall.PROT_WRITE
		flag = os.O_RDWR
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	f, err := os.OpenFile(d.path, flag, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", d.path, err)
	}
	defer f.Close()
	mapped, err := syscall.Mmap(int(f.Fd()), int64(pageBase), int(mapLen), prot, syscall.MAP_SHARED)
	if err != nil {
		return nil, fmt.Errorf("mmap %s: %w", d.path, err)
	}
	defer syscall.Munmap(mapped)
	return fn(mapped[offset : offset+length])
}
