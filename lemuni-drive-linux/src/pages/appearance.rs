//! 设置 → 外观（docs/design.md §5）：强调色（柠檬绿、海蓝、靛紫、珊瑚橙、石墨，加「跟随系统」）、
//! 外观（跟随系统 / 浅色 / 深色）、密度（舒适 / 紧凑）、默认视图与默认卡片大小、隐藏文件与扩展名。
//! 改动立即生效（样式表重新生成，窗格重新显示），存在界面偏好里。右侧是一块随设置变化的预览。

use std::rc::Rc;

use gtk::prelude::*;
use lemuni_kit::browse::{CARD_MAX, CARD_MIN};
use lemuni_kit::{design, prefs, tr};
use serde_json::json;

use super::cards;
use super::{Page, PageBase};
use crate::theme;
use crate::ui;

pub struct AppearancePage {
    base: PageBase,
    host: gtk::Box,
}

impl AppearancePage {
    pub fn new() -> Rc<AppearancePage> {
        let host = ui::vbox(0);
        host.set_vexpand(true);
        Rc::new(AppearancePage { base: PageBase::new(&host), host })
    }

    fn render(&self) {
        while let Some(c) = self.host.first_child() {
            self.host.remove(&c);
        }
        let v = ui::vbox(22);
        ui::margins(&v, 20, 28, 28, 28);
        v.set_size_request(600, -1);
        v.set_halign(gtk::Align::Center);

        // 强调色
        let row = ui::hbox(10);
        let cur = prefs::get_str("accent", "lemon");
        let shown = if cur == "system" || design::ACCENTS.iter().any(|(i, _, _)| *i == cur) { cur.clone() } else { "lemon".into() };
        let name = ui::secondary(&tr(&format!("appearance.accent.{shown}")));
        name.set_margin_start(6);
        let mut group: Option<gtk::ToggleButton> = None;
        let mut ids: Vec<&str> = design::ACCENTS.iter().map(|(id, _, _)| *id).collect();
        ids.push("system");
        for id in ids {
            let b = gtk::ToggleButton::new();
            b.add_css_class("lmd-swatch");
            if id == "system" {
                b.add_css_class("lmd-swatch-system");
                let ok = theme::system_accent().is_some();
                b.set_sensitive(ok || cur == "system");
                b.set_tooltip_text(Some(&if ok { tr("appearance.accent.system") } else { format!("{} · {}", tr("appearance.accent.system"), tr("appearance.no_system_accent")) }));
            } else {
                b.add_css_class(&format!("s-{id}"));
                b.set_tooltip_text(Some(&tr(&format!("appearance.accent.{id}"))));
            }
            b.set_valign(gtk::Align::Center);
            if let Some(g) = &group {
                b.set_group(Some(g));
            } else {
                group = Some(b.clone());
            }
            b.set_active(cur == id);
            let nl = name.clone();
            b.connect_toggled(move |b| {
                if b.is_active() {
                    nl.set_text(&tr(&format!("appearance.accent.{id}")));
                    theme::set_pref("accent", json!(id));
                }
            });
            row.append(&b);
        }
        row.append(&name);
        v.append(&section(&tr("appearance.accent"), &row));

        // 外观
        v.append(&section(
            &tr("appearance.scheme"),
            &choices(
                "appearance",
                "system",
                &[
                    ("system", tr("appearance.scheme.system"), "emblem-system-symbolic"),
                    ("light", tr("appearance.scheme.light"), "weather-clear-symbolic"),
                    ("dark", tr("appearance.scheme.dark"), "weather-clear-night-symbolic"),
                ],
            ),
        ));
        // 密度
        v.append(&section(
            &tr("appearance.density"),
            &choices(
                "density",
                "comfortable",
                &[("comfortable", tr("appearance.density.comfortable"), "view-list-symbolic"), ("compact", tr("appearance.density.compact"), "view-continuous-symbolic")],
            ),
        ));
        // 默认视图与卡片大小
        let dv = ui::vbox(12);
        dv.append(&choices("default_view", "cards", &[("cards", tr("browse.cards"), "view-grid-symbolic"), ("list", tr("browse.list"), "view-list-symbolic")]));
        let size_row = ui::hbox(10);
        size_row.append(&ui::label(&tr("appearance.card_size")));
        let scale = gtk::Scale::with_range(gtk::Orientation::Horizontal, CARD_MIN as f64, CARD_MAX as f64, 4.0);
        scale.set_value(lemuni_kit::browse::clamp_card(prefs::get_i64("default_card", lemuni_kit::browse::CARD_DEFAULT as i64)) as f64);
        scale.set_hexpand(true);
        scale.set_draw_value(false);
        let val = ui::secondary(&format!("{} px", scale.value() as i32));
        val.add_css_class("lmd-num");
        val.set_width_chars(7);
        let val2 = val.clone();
        scale.connect_value_changed(move |s| {
            let n = s.value() as i32;
            val2.set_text(&format!("{n} px"));
            prefs::set("default_card", json!(n));
        });
        size_row.append(&scale);
        size_row.append(&val);
        dv.append(&size_row);
        v.append(&section(&tr("appearance.default_view"), &dv));
        // 隐藏文件、扩展名
        let files = ui::vbox(8);
        let hidden = ui::check(&tr("appearance.show_hidden"), prefs::get_bool("show_hidden", false));
        hidden.connect_toggled(|c| theme::set_pref("show_hidden", json!(c.is_active())));
        let ext = ui::check(&tr("appearance.show_ext"), prefs::get_bool("show_ext", true));
        ext.connect_toggled(|c| theme::set_pref("show_ext", json!(c.is_active())));
        files.append(&hidden);
        files.append(&ext);
        v.append(&section(&tr("appearance.files"), &files));

        let body = ui::hbox(28);
        body.set_halign(gtk::Align::Center);
        body.append(&v);
        body.append(&preview());
        let sw = gtk::ScrolledWindow::builder().hscrollbar_policy(gtk::PolicyType::Never).child(&body).vexpand(true).build();
        self.host.append(&sw);
    }
}

fn section(title: &str, w: &impl IsA<gtk::Widget>) -> gtk::Box {
    let v = ui::vbox(10);
    v.append(&ui::heading(title));
    v.append(w);
    v
}

/// 一组互斥的选择卡片（图标 + 文字），选中即写偏好并立即生效。
fn choices(key: &'static str, def: &str, opts: &[(&'static str, String, &str)]) -> gtk::Box {
    let row = ui::hbox(10);
    let cur = prefs::get_str(key, def);
    let mut group: Option<gtk::ToggleButton> = None;
    for (id, label, icon) in opts {
        let b = gtk::ToggleButton::new();
        b.add_css_class("lmd-choice-card");
        let h = ui::hbox(8);
        h.append(&ui::icon(icon, 16));
        h.append(&gtk::Label::new(Some(label)));
        b.set_child(Some(&h));
        if let Some(g) = &group {
            b.set_group(Some(g));
        } else {
            group = Some(b.clone());
        }
        b.set_active(cur == *id);
        let id = *id;
        b.connect_toggled(move |b| {
            if b.is_active() {
                theme::set_pref(key, json!(id));
            }
        });
        row.append(&b);
    }
    row
}

/// 预览：两张卡片 + 一行选中的列表，颜色、圆角、密度随设置变化。
fn preview() -> gtk::Box {
    let v = ui::vbox(10);
    v.add_css_class("lmd-preview-pane");
    v.set_valign(gtk::Align::Start);
    v.set_size_request(260, -1);
    v.append(&ui::small(&tr("appearance.preview")));
    let row = ui::hbox(10);
    for (kind, name, meta, sel) in [("folder", "Documents", "12-01", true), ("bucket", "photos-2026", "ap-shanghai", false)] {
        let c = ui::vbox(0);
        c.add_css_class("lmd-card");
        if sel {
            c.add_css_class("lmd-card-selected");
        }
        let t = ui::vbox(0);
        t.add_css_class("lmd-thumb");
        t.append(&cards::art(kind, 96, 72));
        c.append(&t);
        let n = ui::label(name);
        n.add_css_class("lmd-card-name");
        ui::ellipsize(&n);
        c.append(&n);
        let m = ui::label(meta);
        m.add_css_class("lmd-card-meta");
        c.append(&m);
        c.set_size_request(118, -1);
        row.append(&c);
    }
    v.append(&row);
    let list = ui::vbox(0);
    for (i, (name, size)) in [("Q4 Report.pdf", "1.2 MB"), ("Budget 2027.xlsx", "86 KB")].iter().enumerate() {
        let r = ui::hbox(8);
        r.add_css_class("lmd-preview-row");
        if i == 0 {
            r.add_css_class("lmd-preview-row-selected");
        }
        r.append(&ui::icon("x-office-document-symbolic", 16));
        let l = ui::label(name);
        l.set_hexpand(true);
        r.append(&l);
        let s = ui::label(size);
        s.add_css_class("lmd-dim");
        r.append(&s);
        list.append(&r);
    }
    v.append(&list);
    let b = gtk::Button::with_label(&tr("appearance.sample_button"));
    b.add_css_class("suggested-action");
    b.set_halign(gtk::Align::Start);
    v.append(&b);
    v
}

impl Page for AppearancePage {
    fn id(&self) -> &'static str {
        "appearance"
    }
    fn base(&self) -> &PageBase {
        &self.base
    }
    fn title(&self) -> String {
        tr("settings.tab.appearance")
    }
    fn reload(self: Rc<Self>) {
        self.render();
        // 不需要读接口：直接标记加载完成
        let me = self.clone();
        self.base.load(Rc::new(|| {}), async move {
            let _ = &me;
            Ok(())
        });
    }
}
