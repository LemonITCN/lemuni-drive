//go:build !windows

package service

import "errors"

var errWindowsOnly = errors.New("只在 Windows 上使用")

func installWindowsUser(*Options) error         { return errWindowsOnly }
func uninstallWindowsUser(*Options) error       { return errWindowsOnly }
func statusWindowsUser(*Options) (State, error) { return StateUnknown, errWindowsOnly }
