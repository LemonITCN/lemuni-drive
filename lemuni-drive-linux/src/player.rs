//! 在线播放窗口（docs/spec.md §15.6）：不把文件下到本机，边下边播。
//!
//! 播放用 GTK 4 自带的 GtkMediaFile（GStreamer 后端：原文件走 souphttpsrc 的区段请求，网盘转码流走 hlsdemux），
//! 画面画在 GtkPicture 上，控制条自己做（播放 / 暂停、进度拖动、音量、清晰度、全屏）。
//! 播放地址：本机守护进程给的 url（127.0.0.1 播放端口）；管理远程服务器时用 path 拼服务器对外地址。
//! 没有做的：倍速（GtkMediaStream 没有播放速率接口，GTK 4 公开接口里取不到 GStreamer 播放器本身）、
//! 画中画（GTK 4 / Wayland 没有画中画窗口的概念）。

use std::cell::{Cell, RefCell};
use std::rc::Rc;

use gtk::prelude::*;
use gtk::{gio, glib};
use lemuni_kit::play::{self, Source};
use lemuni_kit::{tr, tr_args, JsonExt};
use serde_json::{json, Value};

use crate::state::{self, api};
use crate::ui;

/// 「下载」按钮走的下载流程（由打开窗口的文件窗格提供）。
pub type DownloadFn = Rc<dyn Fn(Value)>;

struct Player {
    win: gtk::Window,
    entry: Value,
    download: Option<DownloadFn>,
    /// 管理远程服务器时的服务器对外地址（播放地址用 path 拼在它后面）
    base: Option<String>,
    stack: gtk::Stack,
    picture: gtk::Picture,
    msg_icon: gtk::Image,
    msg: gtk::Label,
    msg_download: gtk::Button,
    play_btn: gtk::Button,
    seek: gtk::Scale,
    time: gtk::Label,
    volume: gtk::ScaleButton,
    quality: gtk::MenuButton,
    full_btn: gtk::Button,
    sources: RefCell<Vec<Source>>,
    current: RefCell<String>,
    media: RefCell<Option<gtk::MediaFile>>,
    /// 每次换源加一：旧媒体对象的回调据此作废
    generation: Cell<u64>,
}

/// 打开播放窗口。download 为「这个格式不能在线播放」时「下载」按钮要走的流程。
pub fn open(e: Value, download: Option<DownloadFn>) {
    if e.b("is_dir") {
        return;
    }
    let win = gtk::Window::builder().title(e.s("name")).default_width(960).default_height(600).build();
    if let Some(p) = crate::window::main_window() {
        win.set_transient_for(Some(&p));
    }
    let base = if state::is_managing() {
        state::with(|s| s.managing.as_ref().map(|m| m.s("url"))).filter(|u| !u.is_empty())
    } else {
        None
    };

    // 画面区：加载中 / 视频 / 音频 / 提示
    let stack = gtk::Stack::new();
    stack.set_vexpand(true);
    stack.set_hexpand(true);
    let sp = gtk::Spinner::new();
    sp.set_size_request(32, 32);
    sp.set_halign(gtk::Align::Center);
    sp.set_valign(gtk::Align::Center);
    sp.start();
    stack.add_named(&sp, Some("loading"));
    let picture = gtk::Picture::new();
    picture.set_can_shrink(true);
    picture.set_hexpand(true);
    picture.set_vexpand(true);
    stack.add_named(&picture, Some("video"));
    let audio = ui::vbox(12);
    audio.set_halign(gtk::Align::Center);
    audio.set_valign(gtk::Align::Center);
    let ai = ui::icon("audio-x-generic-symbolic", 96);
    ai.set_opacity(0.6);
    audio.append(&ai);
    let an = ui::heading(&e.s("name"));
    ui::ellipsize(&an);
    an.set_max_width_chars(48);
    audio.append(&an);
    stack.add_named(&audio, Some("audio"));
    let mb = ui::vbox(10);
    mb.set_halign(gtk::Align::Center);
    mb.set_valign(gtk::Align::Center);
    let msg_icon = ui::icon("dialog-warning-symbolic", 40);
    mb.append(&msg_icon);
    let msg = ui::wrap("");
    msg.set_justify(gtk::Justification::Center);
    msg.set_max_width_chars(60);
    mb.append(&msg);
    let msg_download = gtk::Button::with_label(&tr("player.download"));
    msg_download.add_css_class("suggested-action");
    msg_download.set_halign(gtk::Align::Center);
    mb.append(&msg_download);
    stack.add_named(&mb, Some("message"));

    // 控制条
    let bar = ui::hbox(6);
    bar.add_css_class("lmd-footer");
    let play_btn = gtk::Button::from_icon_name("media-playback-start-symbolic");
    play_btn.add_css_class("flat");
    play_btn.set_tooltip_text(Some(&tr("player.play")));
    bar.append(&play_btn);
    let seek = gtk::Scale::with_range(gtk::Orientation::Horizontal, 0.0, 1.0, 1.0);
    seek.set_draw_value(false);
    seek.set_hexpand(true);
    seek.set_valign(gtk::Align::Center);
    bar.append(&seek);
    let time = ui::small("0:00 / 0:00");
    time.add_css_class("numeric");
    bar.append(&time);
    let volume = gtk::ScaleButton::new(0.0, 1.0, 0.05, &["audio-volume-muted-symbolic", "audio-volume-high-symbolic", "audio-volume-low-symbolic", "audio-volume-medium-symbolic"]);
    volume.set_value(1.0);
    volume.set_tooltip_text(Some(&tr("player.volume")));
    bar.append(&volume);
    let quality = gtk::MenuButton::new();
    quality.set_label(&tr("player.quality"));
    quality.set_tooltip_text(Some(&tr("player.quality")));
    quality.add_css_class("flat");
    quality.set_sensitive(false);
    bar.append(&quality);
    let full_btn = gtk::Button::from_icon_name("view-fullscreen-symbolic");
    full_btn.add_css_class("flat");
    full_btn.set_tooltip_text(Some(&tr("player.fullscreen")));
    bar.append(&full_btn);

    let content = ui::vbox(0);
    content.append(&stack);
    content.append(&bar);
    win.set_child(Some(&content));

    let p = Rc::new(Player {
        win: win.clone(),
        entry: e,
        download,
        base,
        stack,
        picture,
        msg_icon,
        msg,
        msg_download,
        play_btn,
        seek,
        time,
        volume,
        quality,
        full_btn,
        sources: RefCell::new(Vec::new()),
        current: RefCell::new(String::new()),
        media: RefCell::new(None),
        generation: Cell::new(0),
    });
    p.wire();
    ui::keep_alive(&win, p.clone());
    win.present();
    p.load();
}

impl Player {
    fn weak(self: &Rc<Self>) -> std::rc::Weak<Self> {
        Rc::downgrade(self)
    }

    fn wire(self: &Rc<Self>) {
        self.set_controls(false);
        let w = self.weak();
        self.play_btn.connect_clicked(move |_| {
            if let Some(p) = w.upgrade() {
                p.toggle_play();
            }
        });
        let w = self.weak();
        self.seek.connect_change_value(move |_, _, v| {
            if let Some(p) = w.upgrade() {
                if let Some(m) = p.media.borrow().as_ref() {
                    if m.is_seekable() {
                        m.seek((v.max(0.0) * 1_000_000.0) as i64);
                    }
                }
            }
            glib::Propagation::Proceed
        });
        let w = self.weak();
        self.volume.connect_value_changed(move |_, v| {
            if let Some(p) = w.upgrade() {
                if let Some(m) = p.media.borrow().as_ref() {
                    m.set_volume(v);
                    m.set_muted(v <= 0.0);
                }
            }
        });
        let w = self.weak();
        self.full_btn.connect_clicked(move |_| {
            if let Some(p) = w.upgrade() {
                p.toggle_fullscreen();
            }
        });
        let w = self.weak();
        self.win.connect_fullscreened_notify(move |win| {
            if let Some(p) = w.upgrade() {
                let full = win.is_fullscreen();
                p.full_btn.set_icon_name(if full { "view-restore-symbolic" } else { "view-fullscreen-symbolic" });
                p.full_btn.set_tooltip_text(Some(&tr(if full { "player.exit_fullscreen" } else { "player.fullscreen" })));
            }
        });
        // 双击画面切换全屏
        let click = gtk::GestureClick::new();
        let w = self.weak();
        click.connect_pressed(move |_, n, _, _| {
            if n == 2 {
                if let Some(p) = w.upgrade() {
                    p.toggle_fullscreen();
                }
            }
        });
        self.picture.add_controller(click);
        // 空格播放 / 暂停，Esc 退出全屏
        let keys = gtk::EventControllerKey::new();
        let w = self.weak();
        keys.connect_key_pressed(move |_, key, _, _| {
            let Some(p) = w.upgrade() else { return glib::Propagation::Proceed };
            match key {
                gtk::gdk::Key::space => {
                    p.toggle_play();
                    glib::Propagation::Stop
                }
                gtk::gdk::Key::Escape if p.win.is_fullscreen() => {
                    p.win.unfullscreen();
                    glib::Propagation::Stop
                }
                _ => glib::Propagation::Proceed
            }
        });
        self.win.add_controller(keys);
        let w = self.weak();
        self.msg_download.connect_clicked(move |_| {
            if let Some(p) = w.upgrade() {
                if let Some(d) = &p.download {
                    d(p.entry.clone());
                }
            }
        });
        // 关窗即停止播放（释放网络连接）
        let w = self.weak();
        self.win.connect_close_request(move |_| {
            if let Some(p) = w.upgrade() {
                p.stop();
            }
            glib::Propagation::Proceed
        });
    }

    fn set_controls(&self, on: bool) {
        self.play_btn.set_sensitive(on);
        self.seek.set_sensitive(on);
    }

    fn toggle_play(&self) {
        if let Some(m) = self.media.borrow().as_ref() {
            if m.is_ended() {
                m.seek(0);
            }
            m.set_playing(!m.is_playing());
        }
    }

    fn toggle_fullscreen(&self) {
        if self.win.is_fullscreen() {
            self.win.unfullscreen();
        } else {
            self.win.fullscreen();
        }
    }

    fn stop(&self) {
        self.generation.set(self.generation.get() + 1);
        if let Some(m) = self.media.borrow_mut().take() {
            m.set_playing(false);
            m.clear();
        }
        self.picture.set_paintable(None::<&gtk::gdk::Paintable>);
    }

    /// 提示页：text 为提示文字；with_download 为真时显示「下载」按钮。
    fn message(&self, text: &str, with_download: bool) {
        self.msg.set_text(text);
        self.msg_icon.set_icon_name(Some(if with_download { "dialog-information-symbolic" } else { "dialog-warning-symbolic" }));
        self.msg_download.set_visible(with_download && self.download.is_some() && !state::selftest());
        self.stack.set_visible_child_name("message");
        self.set_controls(false);
    }

    /// 向内核取播放地址（POST /fs/play）。
    fn load(self: &Rc<Self>) {
        let path = self.entry.s("path");
        let me = self.clone();
        ui::spawn(async move {
            match api::post_t("/fs/play", json!({"path": path}), 60).await {
                Ok(r) => me.apply(&r),
                Err(err) => me.message(&err.text(), false),
            }
        });
    }

    fn apply(self: &Rc<Self>, r: &Value) {
        // 本机守护进程模式下没有播放端口（url 为空）的档位不能播，直接不列出来
        let list: Vec<Source> = play::sources(r).into_iter().filter(|s| play::resolve(s, self.base.as_deref()).is_some()).collect();
        let def = play::pick_default(r, &self.entry.s("name"), &list);
        *self.sources.borrow_mut() = list;
        self.rebuild_quality();
        match def {
            Some(id) => self.switch(&id),
            None if r.b("transcoding") => self.message(&tr("player.transcoding"), false),
            None => self.message(&tr("player.unsupported"), true),
        }
    }

    /// 清晰度菜单：原画 + 网盘转码流各档，当前档打勾。
    fn rebuild_quality(self: &Rc<Self>) {
        let list = self.sources.borrow().clone();
        self.quality.set_sensitive(!list.is_empty());
        let cur = self.current.borrow().clone();
        if let Some(s) = list.iter().find(|s| s.id == cur) {
            self.quality.set_label(&label_of(s));
        }
        let items: Vec<ui::MenuItem> = list
            .iter()
            .map(|s| {
                let (w, id) = (self.weak(), s.id.clone());
                ui::mi(&label_of(s), if s.id == cur { "object-select-symbolic" } else { "" }, move || {
                    if let Some(p) = w.upgrade() {
                        p.switch(&id);
                    }
                })
            })
            .collect();
        let pop = gtk::Popover::new();
        pop.add_css_class("menu");
        let p2 = pop.clone();
        let b = ui::menu_box(&items, Rc::new(move || p2.popdown()));
        ui::margin(&b, 4);
        pop.set_child(Some(&b));
        self.quality.set_popover(Some(&pop));
    }

    /// 换到 id 这一档；正在播放时保持当前位置。
    fn switch(self: &Rc<Self>, id: &str) {
        let Some(src) = self.sources.borrow().iter().find(|s| s.id == id).cloned() else { return };
        let Some(url) = play::resolve(&src, self.base.as_deref()) else { return };
        let (pos, was_playing) = match self.media.borrow().as_ref() {
            Some(m) => (m.timestamp(), m.is_playing() || !m.is_prepared()),
            None => (0, true),
        };
        self.stop();
        *self.current.borrow_mut() = id.to_string();
        self.rebuild_quality();
        let gen = self.generation.get();
        let media = gtk::MediaFile::for_file(&gio::File::for_uri(&url));
        media.set_volume(self.volume.value());
        media.set_muted(self.volume.value() <= 0.0);
        self.picture.set_paintable(Some(&media));
        self.stack.set_visible_child_name("loading");
        self.set_controls(false);

        let w = self.weak();
        media.connect_prepared_notify(move |m| {
            let Some(p) = w.upgrade() else { return };
            if p.generation.get() != gen || !m.is_prepared() {
                return;
            }
            p.stack.set_visible_child_name(if m.has_video() { "video" } else { "audio" });
            p.set_controls(true);
            let dur = m.duration();
            p.seek.set_range(0.0, (dur as f64 / 1_000_000.0).max(1.0));
            if pos > 0 && m.is_seekable() {
                m.seek(pos);
            }
            if was_playing {
                m.play();
            }
            p.update_time(m);
        });
        let w = self.weak();
        media.connect_timestamp_notify(move |m| {
            if let Some(p) = w.upgrade() {
                if p.generation.get() == gen {
                    p.update_time(m);
                }
            }
        });
        let w = self.weak();
        media.connect_duration_notify(move |m| {
            if let Some(p) = w.upgrade() {
                if p.generation.get() == gen {
                    p.seek.set_range(0.0, (m.duration() as f64 / 1_000_000.0).max(1.0));
                    p.update_time(m);
                }
            }
        });
        let w = self.weak();
        media.connect_playing_notify(move |m| {
            if let Some(p) = w.upgrade() {
                if p.generation.get() == gen {
                    let on = m.is_playing();
                    p.play_btn.set_icon_name(if on { "media-playback-pause-symbolic" } else { "media-playback-start-symbolic" });
                    p.play_btn.set_tooltip_text(Some(&tr(if on { "player.pause" } else { "player.play" })));
                }
            }
        });
        let w = self.weak();
        media.connect_error_notify(move |m| {
            let Some(p) = w.upgrade() else { return };
            if p.generation.get() != gen {
                return;
            }
            if let Some(err) = m.error() {
                // 网盘要会员、转码未完成、格式解不了等：把错误原样告诉用户，清晰度菜单仍可改选「原画」
                p.message(&tr_args("player.failed", &[("e", err.message().to_string())]), false);
            }
        });
        *self.media.borrow_mut() = Some(media);
    }

    fn update_time(&self, m: &gtk::MediaFile) {
        let (ts, dur) = (m.timestamp(), m.duration());
        self.seek.set_value(ts as f64 / 1_000_000.0);
        self.time.set_text(&format!("{} / {}", play::clock(ts), play::clock(dur)));
    }
}

fn label_of(s: &Source) -> String {
    if s.id == play::ORIGINAL {
        tr("player.original")
    } else {
        s.label.clone()
    }
}
