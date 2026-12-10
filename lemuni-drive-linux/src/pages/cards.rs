//! 卡片（图标）视图的卡片（docs/design.md §3）：缩略图区（4:3：图片显示缩略图，文件夹画强调色文件夹，
//! 账号型存储的桶画桶形，其他文件显示按类型着色的文件标签）+ 名称（单行省略）+ 次要信息；
//! 悬停时右上角出现「下载」「更多」。卡片宽度由窗格决定（96–240），改大小时窗格换一个新的工厂让可见卡片重建。
//! 图片缩略图按需读取（只读不太大的图片，最多同时 3 个），解码后裁成 4:3 放在内存缓存里。

use std::cell::{Cell, RefCell};
use std::collections::{HashMap, VecDeque};
use std::f64::consts::PI;
use std::rc::Rc;

use gtk::prelude::*;
use gtk::{gdk, gdk_pixbuf, gio, glib};
use lemuni_kit::browse;
use lemuni_kit::design::Rgb;
use lemuni_kit::{fmt, tr, JsonExt};
use serde_json::Value;

use crate::state;
use crate::ui;

/// 窗格交给卡片的上下文。
pub struct CardCtx {
    pub size: Cell<i32>,
    pub show_ext: Cell<bool>,
    /// 当前目录是账号型存储的根（条目是存储桶）
    pub buckets: Cell<bool>,
    /// 右键或「更多」：以 position 处的条目为对象弹菜单（widget 上的坐标）
    pub menu: RefCell<Option<Rc<dyn Fn(u32, &gtk::Widget, f64, f64)>>>,
    /// 「下载」
    pub download: RefCell<Option<Rc<dyn Fn(Value)>>>,
}

impl CardCtx {
    pub fn new(size: i32) -> Rc<CardCtx> {
        Rc::new(CardCtx { size: Cell::new(size), show_ext: Cell::new(true), buckets: Cell::new(false), menu: RefCell::new(None), download: RefCell::new(None) })
    }
}

fn value(li: &gtk::ListItem) -> Value {
    li.item().map(|o| ui::value_of(&o)).unwrap_or(Value::Null)
}

/// 卡片的次要信息：文件「大小 · 修改时间」，文件夹「修改时间」，桶「地域 · 存储类别」。
pub fn meta_text(e: &Value, bucket: bool) -> String {
    if bucket {
        let x = e.at("extra");
        let parts: Vec<String> = [x.s("region"), x.s("storage_class")].into_iter().filter(|s| !s.is_empty()).collect();
        if !parts.is_empty() {
            return parts.join(" · ");
        }
    }
    let t = e.s("mod_time");
    let date = if t.is_empty() { String::new() } else { short_date(&t) };
    if e.b("is_dir") {
        return date;
    }
    let size = fmt::bytes(e.i("size"));
    if date.is_empty() {
        size
    } else {
        format!("{size} · {date}")
    }
}

/// 卡片上用的短日期（只到日期；今年的省掉年份）。
fn short_date(t: &str) -> String {
    let full = fmt::date(t);
    let Some(day) = full.split_whitespace().next() else {
        return full;
    };
    let year = fmt::local(fmt::now()).chars().take(4).collect::<String>();
    day.strip_prefix(&format!("{year}-")).map(String::from).unwrap_or_else(|| day.to_string())
}

pub fn factory(ctx: Rc<CardCtx>) -> gtk::SignalListItemFactory {
    let f = gtk::SignalListItemFactory::new();
    let c = ctx.clone();
    f.connect_setup(move |_, obj| {
        let Some(li) = obj.downcast_ref::<gtk::ListItem>() else {
            return;
        };
        let card = gtk::Overlay::new();
        card.add_css_class("lmd-card");
        // 卡片按用户设的宽度居中放在格子里，不随列宽拉伸（大小滑块所见即所得）
        card.set_halign(gtk::Align::Center);
        card.set_valign(gtk::Align::Start);
        let v = ui::vbox(0);
        let thumb = gtk::Stack::new();
        thumb.add_css_class("lmd-thumb");
        thumb.set_overflow(gtk::Overflow::Hidden);
        let art = gtk::DrawingArea::new();
        art.set_draw_func(draw_art);
        thumb.add_named(&art, Some("art"));
        // 文件标签：纸张形状，底部是按类型着色的扩展名
        let page = ui::vbox(0);
        page.add_css_class("lmd-tag-page");
        page.set_halign(gtk::Align::Center);
        page.set_valign(gtk::Align::Center);
        let generic = ui::icon("text-x-generic-symbolic", 20);
        generic.add_css_class("lmd-faint");
        generic.set_vexpand(true);
        generic.set_valign(gtk::Align::Center);
        page.append(&generic);
        let tag = gtk::Label::new(None);
        tag.add_css_class("lmd-tag");
        tag.set_margin_start(5);
        tag.set_margin_end(5);
        tag.set_margin_bottom(6);
        page.append(&tag);
        thumb.add_named(&page, Some("tag"));
        let pic = gtk::Picture::new();
        pic.set_can_shrink(true);
        pic.set_keep_aspect_ratio(true);
        thumb.add_named(&pic, Some("pic"));
        v.append(&thumb);
        let name = gtk::Label::new(None);
        name.add_css_class("lmd-card-name");
        name.set_xalign(0.0);
        ui::ellipsize(&name);
        name.set_single_line_mode(true);
        v.append(&name);
        let meta = gtk::Label::new(None);
        meta.add_css_class("lmd-card-meta");
        meta.add_css_class("lmd-num");
        meta.set_xalign(0.0);
        ui::ellipsize(&meta);
        v.append(&meta);
        card.set_child(Some(&v));
        // 悬停快捷操作
        let actions = ui::hbox(4);
        actions.add_css_class("lmd-card-actions");
        actions.set_halign(gtk::Align::End);
        actions.set_valign(gtk::Align::Start);
        let dl = gtk::Button::from_icon_name("folder-download-symbolic");
        dl.set_tooltip_text(Some(&tr("files.download")));
        let more = gtk::Button::from_icon_name("view-more-symbolic");
        more.set_tooltip_text(Some(&tr("files.more")));
        actions.append(&dl);
        actions.append(&more);
        card.add_overlay(&actions);
        let liw = li.downgrade();
        let cx = c.clone();
        dl.connect_clicked(move |_| {
            let Some(li) = liw.upgrade() else { return };
            let f = cx.download.borrow().clone();
            if let Some(f) = f {
                f(value(&li));
            }
        });
        let liw = li.downgrade();
        let cx = c.clone();
        more.connect_clicked(move |b| {
            let Some(li) = liw.upgrade() else { return };
            let f = cx.menu.borrow().clone();
            if let Some(f) = f {
                f(li.position(), b.upcast_ref(), 0.0, b.height() as f64);
            }
        });
        // 右键
        let g = gtk::GestureClick::new();
        g.set_button(gdk::BUTTON_SECONDARY);
        let liw = li.downgrade();
        let cx = c.clone();
        let cw = card.downgrade();
        g.connect_pressed(move |g, _, x, y| {
            let (Some(li), Some(card)) = (liw.upgrade(), cw.upgrade()) else {
                return;
            };
            g.set_state(gtk::EventSequenceState::Claimed);
            let f = cx.menu.borrow().clone();
            if let Some(f) = f {
                f(li.position(), card.upcast_ref(), x, y);
            }
        });
        card.add_controller(g);
        li.set_child(Some(&card));
    });
    let c = ctx;
    f.connect_bind(move |_, obj| {
        let Some(li) = obj.downcast_ref::<gtk::ListItem>() else {
            return;
        };
        let Some(card) = li.child().and_downcast::<gtk::Overlay>() else {
            return;
        };
        let e = value(li);
        let w = c.size.get();
        card.set_size_request(w, -1);
        let Some(v) = card.child().and_downcast::<gtk::Box>() else {
            return;
        };
        let Some(thumb) = v.first_child().and_downcast::<gtk::Stack>() else {
            return;
        };
        let Some(name) = thumb.next_sibling().and_downcast::<gtk::Label>() else {
            return;
        };
        let Some(meta) = name.next_sibling().and_downcast::<gtk::Label>() else {
            return;
        };
        let pad = if crate::theme::compact() { 6 } else { 10 };
        let inner = (w - 2 * pad - 2).max(40);
        thumb.set_size_request(inner, inner * 3 / 4);
        let is_dir = e.b("is_dir");
        let bucket = c.buckets.get() && is_dir;
        let n = e.s("name");
        name.set_text(&browse::display_name(&n, is_dir, c.show_ext.get()));
        card.set_tooltip_text(Some(&n));
        meta.set_text(&meta_text(&e, bucket));
        meta.set_visible(w >= 112);
        let art = thumb.child_by_name("art").and_downcast::<gtk::DrawingArea>();
        let page = thumb.child_by_name("tag").and_downcast::<gtk::Box>();
        let pic = thumb.child_by_name("pic").and_downcast::<gtk::Picture>();
        let (Some(art), Some(page), Some(pic)) = (art, page, pic) else {
            return;
        };
        if is_dir {
            art.set_widget_name(if bucket {
                "bucket"
            } else if !e.at("kind").is_null() {
                "storage"
            } else {
                "folder"
            });
            art.queue_draw();
            thumb.set_visible_child_name("art");
            pic.set_widget_name("");
            return;
        }
        // 文件标签
        page.set_size_request((inner as f64 * 0.42) as i32, (inner as f64 * 0.75 * 0.78) as i32);
        if let Some(tag) = page.last_child().and_downcast::<gtk::Label>() {
            let t = browse::tag_text(&n);
            for cat in ["pdf", "doc", "sheet", "slide", "archive", "code", "image", "video", "audio", "text", "other"] {
                tag.remove_css_class(&format!("k-{cat}"));
            }
            tag.add_css_class(&format!("k-{}", browse::category(&n, false)));
            tag.set_text(&t);
            tag.set_visible(!t.is_empty());
            if let Some(g) = page.first_child() {
                g.set_visible(t.is_empty() || inner >= 120);
            }
        }
        thumb.set_visible_child_name("tag");
        pic.set_widget_name("");
        // 缩略图：图片与视频先向内核要网盘 / 内核生成的缩略图（/fs/thumb），没有时常见图片读原图兜底
        let fallback = browse::thumbable(&n, e.i("size"));
        if fallback || matches!(browse::category(&n, false), "image" | "video") {
            let key = format!("{}|{}|{}", e.s("path"), e.s("mod_time"), e.i("size"));
            pic.set_widget_name(&key);
            let (pw, tw) = (pic.downgrade(), thumb.downgrade());
            let k2 = key.clone();
            thumbs::request(&e.s("path"), e.i("size"), fallback, &key, move |tex| {
                let (Some(pic), Some(thumb)) = (pw.upgrade(), tw.upgrade()) else {
                    return;
                };
                if pic.widget_name() != k2.as_str() {
                    return;
                }
                if let Some(t) = tex {
                    pic.set_paintable(Some(&t));
                    thumb.set_visible_child_name("pic");
                }
            });
        }
    });
    f
}

/// 单独的一个图形（设置页的预览用）：kind 为 folder / storage / bucket。
pub fn art(kind: &str, w: i32, h: i32) -> gtk::DrawingArea {
    let a = gtk::DrawingArea::new();
    a.set_widget_name(kind);
    a.set_content_width(w);
    a.set_content_height(h);
    a.set_draw_func(draw_art);
    a
}

/// 文件夹 / 存储 / 桶的图形（强调色，随外观变化）。
fn draw_art(da: &gtk::DrawingArea, cr: &gtk::cairo::Context, w: i32, h: i32) {
    let a = crate::theme::accent();
    let dark = crate::theme::is_dark();
    let (w, h) = (w as f64, h as f64);
    let kind = da.widget_name();
    let back = a.accent;
    let front = if dark { a.accent.mix(Rgb(0, 0, 0), 0.18) } else { a.accent.mix(Rgb(255, 255, 255), 0.22) };
    let set = |c: Rgb| {
        let (r, g, b) = c.floats();
        cr.set_source_rgb(r, g, b);
    };
    if kind == "bucket" {
        // 桶：上口椭圆 + 略收窄的桶身
        let bw = (w * 0.38).min(h * 0.62);
        let bh = bw * 1.0;
        let (cx, top) = (w / 2.0, (h - bh) / 2.0);
        let ry = bw * 0.14;
        set(back);
        cr.move_to(cx - bw / 2.0, top + ry);
        cr.line_to(cx - bw * 0.40, top + bh - ry);
        cr.save().ok();
        cr.translate(cx, top + bh - ry);
        cr.scale(bw * 0.40, ry);
        cr.arc_negative(0.0, 0.0, 1.0, PI, 0.0);
        cr.restore().ok();
        cr.line_to(cx + bw / 2.0, top + ry);
        cr.close_path();
        let _ = cr.fill();
        set(front);
        cr.save().ok();
        cr.translate(cx, top + ry);
        cr.scale(bw / 2.0, ry);
        cr.arc(0.0, 0.0, 1.0, 0.0, 2.0 * PI);
        cr.restore().ok();
        let _ = cr.fill();
        return;
    }
    // 文件夹：后片带标签，前片稍浅
    let fw = (w * 0.50).min(h * 0.62 / 0.78);
    let fh = fw * 0.78;
    let (x, y) = ((w - fw) / 2.0, (h - fh) / 2.0);
    let r = fw * 0.07;
    let tab_w = fw * 0.40;
    let tab_h = fh * 0.12;
    set(back);
    rounded(cr, x, y, tab_w, tab_h * 2.0, r);
    let _ = cr.fill();
    rounded(cr, x, y + tab_h, fw, fh - tab_h, r);
    let _ = cr.fill();
    set(front);
    rounded(cr, x, y + tab_h + fh * 0.16, fw, fh - tab_h - fh * 0.16, r);
    let _ = cr.fill();
    if kind == "storage" {
        // 存储：前片上一条横线，区别于普通文件夹
        set(back);
        cr.rectangle(x + fw * 0.30, y + fh * 0.66, fw * 0.40, (fh * 0.05).max(1.5));
        let _ = cr.fill();
    }
}

fn rounded(cr: &gtk::cairo::Context, x: f64, y: f64, w: f64, h: f64, r: f64) {
    let r = r.min(w / 2.0).min(h / 2.0);
    cr.new_sub_path();
    cr.arc(x + w - r, y + r, r, -PI / 2.0, 0.0);
    cr.arc(x + w - r, y + h - r, r, 0.0, PI / 2.0);
    cr.arc(x + r, y + h - r, r, PI / 2.0, PI);
    cr.arc(x + r, y + r, r, PI, 1.5 * PI);
    cr.close_path();
}

/// 卡片视图骨架（没缓存过的目录加载时）。
pub fn skeleton_cards(size: i32, n: usize) -> gtk::FlowBox {
    let fb = gtk::FlowBox::new();
    fb.set_selection_mode(gtk::SelectionMode::None);
    fb.set_homogeneous(true);
    fb.set_max_children_per_line(40);
    fb.set_valign(gtk::Align::Start);
    fb.set_row_spacing(12);
    fb.set_column_spacing(12);
    ui::margin(&fb, 18);
    for _ in 0..n {
        let c = ui::vbox(8);
        c.add_css_class("lmd-skel-card");
        c.set_size_request(size, -1);
        let t = ui::vbox(0);
        t.add_css_class("lmd-skel");
        t.set_size_request(-1, (size - 22) * 3 / 4);
        c.append(&t);
        let l = ui::vbox(0);
        l.add_css_class("lmd-skel");
        l.set_size_request((size as f64 * 0.7) as i32, 10);
        l.set_halign(gtk::Align::Start);
        c.append(&l);
        let m = ui::vbox(0);
        m.add_css_class("lmd-skel");
        m.set_size_request((size as f64 * 0.45) as i32, 8);
        m.set_halign(gtk::Align::Start);
        c.append(&m);
        fb.insert(&c, -1);
    }
    fb
}

/// 列表视图骨架行。
pub fn skeleton_rows(n: usize) -> gtk::Box {
    let v = ui::vbox(0);
    ui::margins(&v, 8, 16, 8, 16);
    let widths = [0.42, 0.30, 0.55, 0.36, 0.48, 0.26, 0.40, 0.33];
    for i in 0..n {
        let r = ui::hbox(16);
        r.set_margin_top(9);
        r.set_margin_bottom(9);
        let ic = ui::vbox(0);
        ic.add_css_class("lmd-skel");
        ic.set_size_request(18, 14);
        r.append(&ic);
        let name = ui::vbox(0);
        name.add_css_class("lmd-skel");
        name.set_size_request((360.0 * widths[i % widths.len()]) as i32 + 60, 10);
        name.set_valign(gtk::Align::Center);
        r.append(&name);
        r.append(&ui::spacer());
        for w in [120, 70, 80] {
            let b = ui::vbox(0);
            b.add_css_class("lmd-skel");
            b.set_size_request(w, 10);
            b.set_valign(gtk::Align::Center);
            r.append(&b);
        }
        v.append(&r);
    }
    v
}

/// 缩略图：内存缓存 + 限并发读取。先请求 GET /fs/thumb?size=small（spec §15.6，管理远程服务器时经同一个转发客户端），
/// 没有（404 not_supported、旧内核没有这个接口等）且 fallback 为真时读原图自己缩小。
pub mod thumbs {
    use super::*;
    use std::time::Duration;

    use lemuni_kit::http::Body;

    type Cb = Box<dyn FnOnce(Option<gdk::Texture>)>;

    thread_local! {
        static CACHE: RefCell<HashMap<String, Option<gdk::Texture>>> = RefCell::new(HashMap::new());
        static ORDER: RefCell<VecDeque<String>> = const { RefCell::new(VecDeque::new()) };
        static PENDING: RefCell<HashMap<String, Vec<Cb>>> = RefCell::new(HashMap::new());
        static QUEUE: RefCell<VecDeque<(String, String, i64, bool)>> = const { RefCell::new(VecDeque::new()) };
        static ACTIVE: Cell<usize> = const { Cell::new(0) };
    }

    const MAX_CACHE: usize = 400;
    const MAX_ACTIVE: usize = 3;

    pub fn request(path: &str, size: i64, fallback: bool, key: &str, cb: impl FnOnce(Option<gdk::Texture>) + 'static) {
        if let Some(t) = CACHE.with(|c| c.borrow().get(key).cloned()) {
            cb(t);
            return;
        }
        let first = PENDING.with(|p| {
            let mut p = p.borrow_mut();
            let e = p.entry(key.to_string()).or_default();
            e.push(Box::new(cb));
            e.len() == 1
        });
        if first {
            QUEUE.with(|q| q.borrow_mut().push_front((key.to_string(), path.to_string(), size, fallback)));
            pump();
        }
    }

    fn pump() {
        while ACTIVE.with(|a| a.get()) < MAX_ACTIVE {
            let Some((key, path, size, fallback)) = QUEUE.with(|q| q.borrow_mut().pop_front()) else {
                return;
            };
            ACTIVE.with(|a| a.set(a.get() + 1));
            glib::spawn_future_local(async move {
                let p2 = path.clone();
                let thumb = state::api::run(state::api(), move |c| {
                    let t = c.target("/fs/thumb", &[("path", Some(p2)), ("size", Some("small".into()))]);
                    let (head, data) = c.raw("GET", &t, &[("Accept", "image/*".into())], Body::None, Duration::from_secs(60), None)?;
                    Ok(if head.ok() { Some(data) } else { None })
                })
                .await
                .ok()
                .flatten();
                let mut tex = thumb.and_then(|b| decode(&b));
                if tex.is_none() && fallback {
                    let bytes = state::api::run(state::api(), move |c| c.read_prefix(&path, size as usize + 1)).await.ok();
                    tex = bytes.and_then(|b| decode(&b));
                }
                ACTIVE.with(|a| a.set(a.get() - 1));
                CACHE.with(|c| c.borrow_mut().insert(key.clone(), tex.clone()));
                ORDER.with(|o| {
                    let mut o = o.borrow_mut();
                    o.push_back(key.clone());
                    while o.len() > MAX_CACHE {
                        if let Some(old) = o.pop_front() {
                            CACHE.with(|c| c.borrow_mut().remove(&old));
                        }
                    }
                });
                let cbs = PENDING.with(|p| p.borrow_mut().remove(&key)).unwrap_or_default();
                for cb in cbs {
                    cb(tex.clone());
                }
                pump();
            });
        }
    }

    /// 解码并裁成 4:3（居中），最长边不超过 480 像素。
    fn decode(b: &[u8]) -> Option<gdk::Texture> {
        let stream = gio::MemoryInputStream::from_bytes(&glib::Bytes::from(b));
        let pb = gdk_pixbuf::Pixbuf::from_stream(&stream, None::<&gio::Cancellable>).ok()?;
        let (w, h) = (pb.width() as f64, pb.height() as f64);
        if w < 1.0 || h < 1.0 {
            return None;
        }
        let (cw, ch) = if w / h > 4.0 / 3.0 { (h * 4.0 / 3.0, h) } else { (w, w * 3.0 / 4.0) };
        let sub = pb.new_subpixbuf(((w - cw) / 2.0) as i32, ((h - ch) / 2.0) as i32, cw.max(1.0) as i32, ch.max(1.0) as i32);
        let scale = (480.0 / cw).min(1.0);
        let out = if scale < 1.0 { sub.scale_simple((cw * scale) as i32, (ch * scale) as i32, gdk_pixbuf::InterpType::Bilinear)? } else { sub };
        #[allow(deprecated)]
        Some(gdk::Texture::for_pixbuf(&out))
    }
}
