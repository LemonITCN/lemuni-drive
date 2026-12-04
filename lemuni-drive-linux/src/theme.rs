//! 外观（docs/design.md §1、§5）：深浅色、强调色、密度，以及由设计令牌生成的应用样式表。
//!
//! GTK 4 自己不读桌面门户的配色偏好（那是 libadwaita 做的），这里读 `org.freedesktop.portal.Settings`
//! 的 `org.freedesktop.appearance` 下 `color-scheme`（1 为深色）与 `accent-color`（系统强调色，(ddd)），
//! 并监听变化。用户在「设置 → 外观」里固定了浅色 / 深色时以用户为准；门户不可用时沿用 GTK 设置（主题名带 dark 也算深色）。
//! GTK 4.6 的 CSS 没有变量，所以深浅色、强调色、密度一变就由 `lemuni_kit::design::css` 重新生成整张样式表。
//! 自测时直接指定深浅色。

use std::cell::{Cell, RefCell};
use std::rc::Rc;

use gtk::prelude::*;
use gtk::{gdk, gio, glib};
use lemuni_kit::design::{self, Accent, Rgb};
use lemuni_kit::prefs;

thread_local! {
    static FORCED: Cell<Option<bool>> = const { Cell::new(None) };
    static PORTAL_DARK: Cell<Option<bool>> = const { Cell::new(None) };
    static SYSTEM_ACCENT: Cell<Option<Rgb>> = const { Cell::new(None) };
    static PROXY: RefCell<Option<gio::DBusProxy>> = const { RefCell::new(None) };
    static PROVIDER: RefCell<Option<gtk::CssProvider>> = const { RefCell::new(None) };
    static LISTENERS: RefCell<Vec<Rc<dyn Fn() -> bool>>> = const { RefCell::new(Vec::new()) };
    static APPLIED: RefCell<String> = const { RefCell::new(String::new()) };
}

pub fn init() {
    if let Some(d) = gdk::Display::default() {
        let p = gtk::CssProvider::new();
        gtk::style_context_add_provider_for_display(&d, &p, gtk::STYLE_PROVIDER_PRIORITY_APPLICATION);
        PROVIDER.with(|x| *x.borrow_mut() = Some(p));
    }
    if let Some(s) = gtk::Settings::default() {
        // 别处（例如主题切换）改了深浅色时跟着重新生成样式
        s.connect_gtk_theme_name_notify(|_| refresh());
    }
    refresh();
    if FORCED.with(|f| f.get()).is_some() {
        return;
    }
    // 读门户的配色偏好与系统强调色（异步，不阻塞启动）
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
            for key in ["color-scheme", "accent-color"] {
                let args = ("org.freedesktop.appearance", key).to_variant();
                proxy.call("Read", Some(&args), gio::DBusCallFlags::NONE, 2000, None::<&gio::Cancellable>, move |r| {
                    if let Ok(v) = r {
                        apply_portal(key, &v);
                    }
                });
            }
            proxy.connect_local("g-signal", false, |vals| {
                let name = vals.get(2).and_then(|v| v.get::<String>().ok()).unwrap_or_default();
                if name == "SettingChanged" {
                    if let Some(params) = vals.get(3).and_then(|v| v.get::<glib::Variant>().ok()) {
                        let ns = params.child_value(0).str().map(String::from).unwrap_or_default();
                        let key = params.child_value(1).str().map(String::from).unwrap_or_default();
                        if ns == "org.freedesktop.appearance" && (key == "color-scheme" || key == "accent-color") {
                            apply_portal(&key, &params.child_value(2));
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
fn unwrap_variant(v: &glib::Variant) -> glib::Variant {
    let mut cur = v.clone();
    for _ in 0..4 {
        if let Some(inner) = cur.as_variant() {
            cur = inner;
        } else if cur.type_().as_str() == "(v)" && cur.n_children() == 1 {
            cur = cur.child_value(0);
        } else {
            break;
        }
    }
    cur
}

fn apply_portal(key: &str, v: &glib::Variant) {
    let v = unwrap_variant(v);
    match key {
        "color-scheme" => {
            if let Some(n) = v.get::<u32>() {
                PORTAL_DARK.with(|d| d.set(Some(n == 1)));
                refresh();
            }
        }
        // (ddd)，每项 0–1；超出范围表示没有设置
        "accent-color" if v.type_().as_str() == "(ddd)" => {
            let c = |i: usize| v.child_value(i).get::<f64>().unwrap_or(-1.0);
            let (r, g, b) = (c(0), c(1), c(2));
            if [r, g, b].iter().all(|x| (0.0..=1.0).contains(x)) {
                let to = |x: f64| (x * 255.0).round() as u8;
                SYSTEM_ACCENT.with(|a| a.set(Some(Rgb(to(r), to(g), to(b)))));
                refresh();
            }
        }
        _ => {}
    }
}

/// 当前是否深色（自测强制 > 用户在设置里固定 > 门户 > GTK 主题名）。
pub fn is_dark() -> bool {
    if let Some(f) = FORCED.with(|f| f.get()) {
        return f;
    }
    match prefs::get_str("appearance", "system").as_str() {
        "light" => return false,
        "dark" => return true,
        _ => {}
    }
    if let Some(d) = PORTAL_DARK.with(|d| d.get()) {
        return d;
    }
    gtk::Settings::default().and_then(|s| s.gtk_theme_name()).is_some_and(|n| n.to_lowercase().contains("dark"))
}

/// 门户是否提供了系统强调色（设置页据此显示「跟随系统」是否可用）。
pub fn system_accent() -> Option<Rgb> {
    SYSTEM_ACCENT.with(|a| a.get())
}

/// 当前强调色（随深浅色变化）。
pub fn accent() -> Accent {
    design::accent(&prefs::get_str("accent", "lemon"), is_dark(), system_accent())
}

pub fn compact() -> bool {
    prefs::get_str("density", "comfortable") == "compact"
}

/// 重新生成样式表并通知界面（只在内容真的变了时才重新加载）。
pub fn refresh() {
    let dark = is_dark();
    if let Some(s) = gtk::Settings::default() {
        if s.is_gtk_application_prefer_dark_theme() != dark {
            s.set_gtk_application_prefer_dark_theme(dark);
        }
    }
    let css = design::css(dark, &accent(), compact());
    let same = APPLIED.with(|a| *a.borrow() == css);
    if same {
        return;
    }
    PROVIDER.with(|p| {
        if let Some(p) = p.borrow().as_ref() {
            p.load_from_data(&css);
        }
    });
    APPLIED.with(|a| *a.borrow_mut() = css);
    notify();
}

fn notify() {
    let list: Vec<Rc<dyn Fn() -> bool>> = LISTENERS.with(|l| l.borrow().clone());
    let mut dead = Vec::new();
    for f in &list {
        if !f() {
            dead.push(f.clone());
        }
    }
    if !dead.is_empty() {
        LISTENERS.with(|l| l.borrow_mut().retain(|x| !dead.iter().any(|d| Rc::ptr_eq(x, d))));
    }
}

/// 外观变化时回调（回调返回 false 时取消）。自己画的图形（文件夹、品牌色方块）靠它重画。
pub fn on_change(f: impl Fn() -> bool + 'static) {
    LISTENERS.with(|l| l.borrow_mut().push(Rc::new(f)));
}

/// 改一项外观偏好并立即生效。
pub fn set_pref(key: &str, v: serde_json::Value) {
    prefs::set(key, v);
    let before = APPLIED.with(|a| a.borrow().clone());
    refresh();
    // 样式没变（例如隐藏文件、扩展名、默认视图）也通知界面重新显示
    if APPLIED.with(|a| *a.borrow() == before) {
        notify();
    }
}

/// 自测：指定深浅色（不再跟随门户与偏好）。
pub fn force(dark: bool) {
    FORCED.with(|f| f.set(Some(dark)));
    refresh();
}
