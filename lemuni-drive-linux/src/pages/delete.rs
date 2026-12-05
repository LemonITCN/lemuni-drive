//! 删除确认框（docs/spec.md §8.3「删除确认」）：先调 `POST /fs/delete-info` 看每个条目进哪种回收站、
//! 能否彻底删除，再给「移到回收站」（默认）、「彻底删除」、「取消」三个按钮。
//! 回收站关闭（保留 0 天）时只有「彻底删除」；没有 purge 权限时没有「彻底删除」；
//! 有 LemuniDrive 模拟的回收站（emulated）条目时，在「移到回收站」的说明旁放「i」，点开说明 .lemuni-trash。

use std::rc::Rc;

use gtk::prelude::*;
use lemuni_kit::{tr, tr_args, JsonExt};
use serde_json::{json, Value};

use crate::state::api;
use crate::ui::{self, Sheet};

/// 用户的选择：移到回收站 / 彻底删除。
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum Choice {
    Trash,
    Purge,
}

/// 建好的确认框（自测直接拿来截图）。
pub struct DeleteDialog {
    pub sheet: Rc<Sheet>,
    /// 模拟回收站的说明「i」（没有 emulated 条目时为 None）
    pub info: Option<gtk::MenuButton>,
    rx: async_channel::Receiver<Option<Choice>>,
}

/// 次要的换行说明文字。
fn dim(text: &str) -> gtk::Label {
    let l = ui::wrap(text);
    l.add_css_class("dim-label");
    // 换行标签给个最小宽度，否则对话框按最窄排版、一行只剩几个字
    l.set_width_chars(40);
    l.set_max_width_chars(56);
    l
}

/// 统一路径的第一段就是存储名。
fn storage_of(path: &str) -> String {
    path.trim_start_matches('/').split('/').next().unwrap_or_default().to_string()
}

/// 「i」里的说明：哪些存储是模拟回收站、保留几天。info.mode 为 mixed 时列出存储名（最多 3 个）。
fn emulated_text(info: &Value) -> Option<String> {
    let items: Vec<Value> = info.arr("items").into_iter().filter(|it| it.s("mode") == "emulated").collect();
    if items.is_empty() {
        return None;
    }
    let days = items.iter().map(|it| it.i("days")).filter(|d| *d > 0).min().unwrap_or_else(|| info.i("days"));
    let body = tr_args("files.del_emulated_body", &[("days", days.to_string())]);
    if info.s("mode") != "mixed" {
        return Some(format!("{}{}", tr("files.del_emulated_one"), body));
    }
    let mut names: Vec<String> = Vec::new();
    for it in &items {
        let n = storage_of(&it.s("path"));
        if !n.is_empty() && !names.contains(&n) {
            names.push(n);
        }
    }
    let more = names.len() > 3;
    names.truncate(3);
    let sep = if lemuni_kit::strings::is_zh() { "、" } else { ", " };
    let mut list = names.iter().map(|n| format!("\u{201C}{n}\u{201D}")).collect::<Vec<_>>().join(sep);
    if more {
        list = tr_args("files.del_names_more", &[("names", list)]);
    }
    Some(format!("{}{}", tr_args("files.del_emulated_some", &[("names", list)]), body))
}

/// 建确认框。names：要删除的条目名（只用第一个与数量）；info：delete-info 的返回（取不到时 None：
/// 照样给两个按钮，不显示「i」）；purge_default：Shift+Delete 进来时默认焦点放在「彻底删除」。
pub fn build(names: &[String], info: Option<&Value>, purge_default: bool) -> DeleteDialog {
    let title = if names.len() == 1 { tr_args("files.delete_one", &[("name", names[0].clone())]) } else { tr_args("files.delete_many", &[("n", names.len().to_string())]) };
    let s = Sheet::new(&tr("files.delete"), "", 460);
    s.ok.set_visible(false);
    let head = ui::heading(&title);
    head.set_wrap(true);
    head.set_wrap_mode(gtk::pango::WrapMode::WordChar);
    head.set_max_width_chars(48);
    s.body.append(&head);

    let mode = info.map(|v| v.s("mode")).unwrap_or_default();
    let off = mode == "off";
    // 取不到说明时按「能彻底删除」处理：真没权限时内核会报错
    let can_purge = info.map(|v| v.b("can_purge")).unwrap_or(true);
    let days = info.map(|v| v.i("days")).unwrap_or(0);
    let mut info_btn = None;

    let detail = ui::vbox(6);
    if off {
        detail.append(&dim(&tr("files.del_off_detail")));
    } else {
        let t = if days > 0 { tr_args("files.del_trash_detail", &[("days", days.to_string())]) } else { tr("files.delete_detail") };
        let row = ui::hbox(2);
        row.append(&dim(&t));
        if let Some(text) = info.and_then(emulated_text) {
            let i = ui::info(&text);
            i.set_tooltip_text(Some(&tr("files.del_emulated_tip")));
            i.set_valign(gtk::Align::Start);
            row.append(&i);
            info_btn = Some(i);
        }
        detail.append(&row);
        // 多个条目里有的存储回收站已关闭：这些会直接彻底删除
        let n_off = info.map(|v| v.arr("items").iter().filter(|it| it.s("mode") == "off").count()).unwrap_or(0);
        if mode == "mixed" && n_off > 0 {
            let w = ui::wrap(&tr_args("files.del_some_off", &[("n", n_off.to_string())]));
            w.set_width_chars(40);
            w.set_max_width_chars(56);
            detail.append(&w);
        }
        if can_purge {
            detail.append(&dim(&tr("files.del_purge_detail")));
        }
    }
    s.body.append(&detail);

    let (tx, rx) = async_channel::bounded::<Option<Choice>>(1);
    let mut default_btn: Option<gtk::Button> = None;
    // 按钮顺序（从左到右）：取消、彻底删除、移到回收站；默认是最右边的「移到回收站」
    if off || can_purge {
        let b = gtk::Button::with_label(&tr("files.delete_permanently"));
        b.add_css_class("destructive-action");
        let t = tx.clone();
        // 回收站关闭时「彻底删除」走普通删除（内核本来就直接删除），不额外要求 purge 权限
        let choice = if off { Choice::Trash } else { Choice::Purge };
        b.connect_clicked(move |_| {
            let _ = t.try_send(Some(choice));
        });
        s.footer.append(&b);
        if off || purge_default {
            default_btn = Some(b);
        }
    }
    if !off {
        let b = gtk::Button::with_label(&tr("files.move_to_trash"));
        b.add_css_class("suggested-action");
        let t = tx.clone();
        b.connect_clicked(move |_| {
            let _ = t.try_send(Some(Choice::Trash));
        });
        s.footer.append(&b);
        if default_btn.is_none() {
            default_btn = Some(b);
        }
    }
    if let Some(b) = &default_btn {
        s.win.set_default_widget(Some(b));
        let b = b.clone();
        gtk::glib::idle_add_local_once(move || {
            b.grab_focus();
        });
    }
    s.on_close(move || {
        let _ = tx.try_send(None);
    });
    DeleteDialog { sheet: s, info: info_btn, rx }
}

/// 问用户怎么删除：先取 delete-info（失败也照样弹框），返回 None 为取消。自测时不弹框。
pub async fn ask(paths: &[String], names: &[String], purge_default: bool) -> Option<Choice> {
    if crate::state::selftest() || paths.is_empty() {
        return None;
    }
    let info = api::post("/fs/delete-info", json!({ "paths": paths })).await.ok();
    let d = build(names, info.as_ref(), purge_default);
    d.sheet.present();
    let r = d.rx.recv().await.unwrap_or(None);
    d.sheet.close();
    r
}

/// 删除条目（逐个 /fs/delete），沿用 run_op 的错误提示；after 在结束（成功或失败）后调用。
pub fn delete_entries(list: Vec<Value>, purge_default: bool, after: impl Fn() + 'static) {
    if list.is_empty() {
        return;
    }
    ui::spawn(async move {
        let paths: Vec<String> = list.iter().map(|e| e.s("path")).collect();
        let names: Vec<String> = list.iter().map(|e| e.s("name")).collect();
        let Some(choice) = ask(&paths, &names, purge_default).await else {
            return;
        };
        let permanent = choice == Choice::Purge;
        super::run_op(
            async move {
                for p in paths {
                    api::post("/fs/delete", json!({"path": p, "permanent": permanent})).await?;
                }
                Ok(())
            },
            after,
        );
    });
}

#[cfg(test)]
mod tests {
    use super::storage_of;

    #[test]
    fn storage_name() {
        assert_eq!(storage_of("/Workspace/Documents/a.txt"), "Workspace");
        assert_eq!(storage_of("/Archive"), "Archive");
    }
}
