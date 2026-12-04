package uc

import (
	"context"
	"errors"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/quark"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/quark/quarkfake"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

func TestConformance(t *testing.T) {
	f, v := quarkfake.New(t, Variant())
	d := quark.NewDriver(v)
	s, err := d.Open(context.Background(), vfs.Config{"cookie": f.NewSession()},
		vfs.Deps{HTTPClient: f.Srv.Client(), SaveConfig: func(context.Context, map[string]any) error { return nil }, SpoolDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	vfstest.Run(t, s, vfstest.Options{Features: d.Features(nil), BigSize: 9 << 20})
}

func TestInfo(t *testing.T) {
	d, ok := vfs.Lookup("uc")
	if !ok {
		t.Fatal("uc 驱动没有注册")
	}
	info := d.Info()
	if info.Name != "UC 网盘" || len(info.Auth.Modes) != 2 || !info.Auth.IsWebViewMode(quark.ModeLogin) {
		t.Errorf("Info = %+v", info.Auth)
	}
	for _, o := range info.Fields[0].Options {
		if o.Value == quark.ModeQR {
			t.Errorf("UC 网盘不应提供扫码登录")
		}
	}
	f, v := quarkfake.New(t, Variant())
	if _, err := quark.NewDriver(v).StartAuth(context.Background(), vfs.Config{"login_mode": quark.ModeQR}, vfs.Deps{HTTPClient: f.Srv.Client()}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("UC 扫码应为 ErrNotSupported：%v", err)
	}
	st, err := quark.NewDriver(v).StartAuth(context.Background(), vfs.Config{}, vfs.Deps{HTTPClient: f.Srv.Client()})
	if err != nil || st.Current().Kind != "webview" || st.Current().WebView.CookieDomains[0] != "uc.cn" {
		t.Errorf("UC 默认登录方式应为官方登录页：%v", err)
	}
}
