//go:build !unix && !windows

package localctl

import (
	"context"
	"errors"
	"log/slog"
	"net"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
)

var errUnsupported = errors.New("本平台不支持本机控制通道")

func address(datadir.Dir) (string, error) { return "", errUnsupported }

func listen(datadir.Dir, *slog.Logger) (*Listener, error) { return nil, errUnsupported }

func dial(context.Context, datadir.Dir) (net.Conn, error) { return nil, errUnsupported }

func listenPath(string, *slog.Logger) (*Listener, error) { return nil, errUnsupported }
