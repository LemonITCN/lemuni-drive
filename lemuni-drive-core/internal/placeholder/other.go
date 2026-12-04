//go:build !windows || !(amd64 || arm64)

package placeholder

import "context"

// SyncRoot 在本平台不可用。
type SyncRoot struct{}

// Supported 报告本平台是否支持系统级占位。
func Supported() error { return ErrUnsupported }

// DefaultPath 在本平台不可用。
func DefaultPath(name string) (string, error) { return "", ErrUnsupported }

// Start 在本平台返回 ErrUnsupported。
func Start(ctx context.Context, opt Options) (*SyncRoot, error) {
	if err := validateID(opt.ID); err != nil {
		return nil, err
	}
	return nil, ErrUnsupported
}

// Stop 无操作。
func (s *SyncRoot) Stop() error { return nil }

// Unregister 在本平台返回 ErrUnsupported。
func (s *SyncRoot) Unregister() error { return ErrUnsupported }

// Pin 在本平台返回 ErrUnsupported。
func (s *SyncRoot) Pin(rel string, pin bool) error { return ErrUnsupported }

// Free 在本平台返回 ErrUnsupported。
func (s *SyncRoot) Free(rel string) error { return ErrUnsupported }

// Status 返回空状态。
func (s *SyncRoot) Status() Status { return Status{} }
