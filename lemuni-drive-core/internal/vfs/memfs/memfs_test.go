package memfs

import (
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

func TestConformance(t *testing.T) {
	vfstest.Run(t, New(), vfstest.Options{})
}
