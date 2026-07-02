//go:build !linux

package memory

import (
	"context"
	"fmt"
)

// DevMemAccessor is unavailable on non-Linux platforms.
type DevMemAccessor struct{}

// NewDevMemAccessor reports that /dev/mem is Linux-only.
func NewDevMemAccessor(path string, regions []Region) (*DevMemAccessor, error) {
	return nil, fmt.Errorf("devmem backend is only supported on Linux")
}

// Read is unavailable on non-Linux platforms.
func (d *DevMemAccessor) Read(ctx context.Context, address uint64, length uint64) ([]byte, error) {
	return nil, fmt.Errorf("devmem backend is only supported on Linux")
}

// ReadValue is unavailable on non-Linux platforms.
func (d *DevMemAccessor) ReadValue(ctx context.Context, address uint64, widthBits int) (uint64, error) {
	return 0, fmt.Errorf("devmem backend is only supported on Linux")
}

// WriteValue is unavailable on non-Linux platforms.
func (d *DevMemAccessor) WriteValue(ctx context.Context, address uint64, widthBits int, value uint64) error {
	return fmt.Errorf("devmem backend is only supported on Linux")
}
