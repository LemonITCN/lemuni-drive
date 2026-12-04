//! 浅色 / 深色跟随系统与应用样式。
//!
//! GTK 4 自己不读桌面门户的配色偏好（那是 libadwaita 做的），这里读 `org.freedesktop.portal.Settings`
//! 的 `org.freedesktop.appearance color-scheme`（1 为深色）并监听变化，设到 `gtk-application-prefer-dark-theme`；
//! 门户不可用时沿用 GTK 设置（主题名带 dark 也算深色）。自测时直接指定深浅色。

use std::cell::{Cell, RefCell};

use gtk::prelude::*;
use gtk::{gdk, gio, glib};

thread_local! {
    static FORCED: Cell<Option<bool>> = const { Cell::new(None) };
    static PROXY: RefCell<Option<gio::DBusProxy>> = const { RefCell::new(None) };
}

const CSS: &str = r#"
.lmd-small { font-size: smaller; }
.lmd-error-text { color: @error_color; }
.lmd-banner { padding: 6px 14px; border-bottom: 1px solid alpha(currentColor, 0.12); }
.lmd-banner.info { background: alpha(@theme_selected_bg_color, 0.14); }
.lmd-banner.warn { background: alpha(@warning_color, 0.16); }
.lmd-banner.error { background: alpha(@error_color, 0.14); }
.lmd-sidebar-group { font-size: smaller; font-weight: bold; opacity: 0.6; margin-top: 10px; }
.lmd-sidebar-footer { padding: 8px 12px; border-top: 1px solid alpha(currentColor, 0.1); }
.lmd-badge { font-size: smaller; font-weight: 600; opacity: 0.7; }
.lmd-menuitem { padding: 4px 10px; min-height: 24px; }
.lmd-menuitem label { font-weight: normal; }
.lmd-footer { padding: 4px 12px; border-top: 1px solid alpha(currentColor, 0.1); }
.lmd-grid-item { padding: 8px 4px; border-radius: 6px; }
.lmd-section-title { font-weight: bold; }
.lmd-addr { padding: 2px 8px; border-radius: 6px; background: alpha(currentColor, 0.06); }
.lmd-step { opacity: 0.5; }
.lmd-step.current { opacity: 1; font-weight: bold; }
.lmd-preview-text { font-family: monospace; }
"#;

pub fn init() {
    if let Some(d) = gdk::Display::default() {
        let p = gtk::CssProvider::new();
        p.load_from_data(CSS);
        gtk::style_context_add_provider_for_display(&d, &p, gtk::STYLE_PROVIDER_PRIORITY_APPLICATION);
    }
    if FORCED.with(|f| f.get()).is_some() {
        return;
    }
    // 读门户的配色偏好（异步，不阻塞启动）
    gio::DBusProxy::for_bus(
        gio::BusType::Session,
        gio::DBusProxyFlags::NONE,
        None,
        "org.freedesktop.portal.Desktop",
        "/org/freedesktop/portal/desktop",
        "org.freedesktop.portal.Settings",
        None::<&gio::Cancellable>,
        |res| {
            let Ok(proxy) = res else { return };
            let args = ("org.freedesktop.appearance", "color-scheme").to_variant();
            proxy.call("Read", Some(&args), gio::DBusCallFlags::NONE, 2000, None::<&gio::Cancellable>, |r| {
                if let Ok(v) = r {
                    apply_scheme(&v);
                }
            });
            proxy.connect_local("g-signal", false, |vals| {
                let name = vals.get(2).and_then(|v| v.get::<String>().ok()).unwrap_or_default();
                if name == "SettingChanged" {
                    if let Some(params) = vals.get(3).and_then(|v| v.get::<glib::Variant>().ok()) {
                        let ns = params.child_value(0).str().map(String::from).unwrap_or_default();
                        let key = params.child_value(1).str().map(String::from).unwrap_or_default();
                        if ns == "org.freedesktop.appearance" && key == "color-scheme" {
                            apply_scheme(&params.child_value(2));
                        }
                    }
                }
                None
            });
            PROXY.with(|p| *p.borrow_mut() = Some(proxy));
        },
    );
}

/// 门户返回的值可能多包几层 variant（v / (v)）。
fn apply_scheme(v: &glib::Variant) {
    let mut cur = v.clone();
    for _ in 0..4 {
        if let Some(n) = cur.get::<u32>() {
            set_dark(n == 1);
            return;
        }
        if cur.is_container() && cur.n_children() > 0 {
            cur = cur.child_value(0);
        } else if let Some(inner) = cur.as_variant() {
            cur = inner;
        } else {
            return;
        }
    }
}

fn set_dark(dark: bool) {
    if FORCED.with(|f| f.get()).is_some() {
        return;
    }
    if let Some(s) = gtk::Settings::default() {
        s.set_gtk_application_prefer_dark_theme(dark);
    }
}

/// 自测：指定深浅色（不再跟随门户）。
pub fn force(dark: bool) {
    FORCED.with(|f| f.set(Some(dark)));
    if let Some(s) = gtk::Settings::default() {
        s.set_gtk_application_prefer_dark_theme(dark);
    }
}
