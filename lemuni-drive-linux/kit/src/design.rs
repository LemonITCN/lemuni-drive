//! 全端统一的设计令牌（docs/design.md §1、§5）与由它生成的 GTK 样式表。
//!
//! 颜色、圆角、间距按设计规范逐项取值；强调色可由用户在「设置 → 外观」里换（五种预设 + 跟随系统），
//! 深浅色下各有一套 accent / accent-soft / accent-ink。GTK 4.6 的 CSS 没有 var()，所以每次深浅色、强调色、
//! 密度变化时重新生成整张样式表（`css`）。纯字符串，不依赖 GTK，可单元测试。

/// 一个颜色（0–255）。
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Rgb(pub u8, pub u8, pub u8);

impl Rgb {
    pub const fn hex(v: u32) -> Rgb {
        Rgb((v >> 16) as u8, (v >> 8) as u8, v as u8)
    }
    pub fn css(self) -> String {
        format!("#{:02X}{:02X}{:02X}", self.0, self.1, self.2)
    }
    /// 带不透明度的 CSS 写法。
    pub fn alpha(self, a: f64) -> String {
        format!("rgba({},{},{},{:.3})", self.0, self.1, self.2, a)
    }
    /// 与 other 按 t（0 = 自己，1 = other）混合。
    pub fn mix(self, other: Rgb, t: f64) -> Rgb {
        let m = |a: u8, b: u8| (a as f64 + (b as f64 - a as f64) * t).round().clamp(0.0, 255.0) as u8;
        Rgb(m(self.0, other.0), m(self.1, other.1), m(self.2, other.2))
    }
    pub fn floats(self) -> (f64, f64, f64) {
        (self.0 as f64 / 255.0, self.1 as f64 / 255.0, self.2 as f64 / 255.0)
    }
    /// WCAG 相对亮度。
    pub fn luminance(self) -> f64 {
        let f = |c: u8| {
            let c = c as f64 / 255.0;
            if c <= 0.03928 {
                c / 12.92
            } else {
                ((c + 0.055) / 1.055).powf(2.4)
            }
        };
        0.2126 * f(self.0) + 0.7152 * f(self.1) + 0.0722 * f(self.2)
    }
}

/// WCAG 对比度。
pub fn contrast(a: Rgb, b: Rgb) -> f64 {
    let (la, lb) = (a.luminance(), b.luminance());
    let (hi, lo) = if la > lb { (la, lb) } else { (lb, la) };
    (hi + 0.05) / (lo + 0.05)
}

/// 中性色令牌（§1 表格）。
#[derive(Clone, Copy, Debug)]
pub struct Neutral {
    pub bg: Rgb,
    pub win: Rgb,
    pub side: Rgb,
    pub surface: Rgb,
    pub surface2: Rgb,
    pub line: Rgb,
    pub fg: Rgb,
    pub fg2: Rgb,
    pub fg3: Rgb,
    pub warn: Rgb,
    pub warn_soft: Rgb,
    pub danger: Rgb,
}

pub const LIGHT: Neutral = Neutral {
    bg: Rgb::hex(0xEEF1EE),
    win: Rgb::hex(0xF8FAF8),
    side: Rgb::hex(0xF1F4F1),
    surface: Rgb::hex(0xFFFFFF),
    surface2: Rgb::hex(0xF4F7F4),
    line: Rgb::hex(0xE1E7E1),
    fg: Rgb::hex(0x17201A),
    fg2: Rgb::hex(0x5C685F),
    fg3: Rgb::hex(0x8B968E),
    warn: Rgb::hex(0xC27A12),
    warn_soft: Rgb::hex(0xFBF0DD),
    danger: Rgb::hex(0xC8463C),
};

pub const DARK: Neutral = Neutral {
    bg: Rgb::hex(0x0F1311),
    win: Rgb::hex(0x161B18),
    side: Rgb::hex(0x131815),
    surface: Rgb::hex(0x1C221E),
    surface2: Rgb::hex(0x212823),
    line: Rgb::hex(0x2A322D),
    fg: Rgb::hex(0xE8EEE9),
    fg2: Rgb::hex(0xA3ADA6),
    fg3: Rgb::hex(0x6F7A72),
    warn: Rgb::hex(0xE0A54A),
    warn_soft: Rgb::hex(0x3A2E18),
    danger: Rgb::hex(0xE36B60),
};

pub fn neutral(dark: bool) -> &'static Neutral {
    if dark {
        &DARK
    } else {
        &LIGHT
    }
}

/// 一套强调色（accent / accent-soft / accent-ink）。
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Accent {
    pub accent: Rgb,
    pub soft: Rgb,
    pub ink: Rgb,
}

/// 预设强调色（§5）：id、浅色、深色。顺序即设置页里的顺序。
pub const ACCENTS: [(&str, Accent, Accent); 5] = [
    ("lemon", Accent { accent: Rgb::hex(0x2F9E57), soft: Rgb::hex(0xE3F3E8), ink: Rgb::hex(0x1F7A40) }, Accent { accent: Rgb::hex(0x4CC277), soft: Rgb::hex(0x1D3325), ink: Rgb::hex(0x7FDCA0) }),
    ("ocean", Accent { accent: Rgb::hex(0x1F7FC9), soft: Rgb::hex(0xE1EEF9), ink: Rgb::hex(0x135E99) }, Accent { accent: Rgb::hex(0x4BA3E8), soft: Rgb::hex(0x172B3D), ink: Rgb::hex(0x8CC6F2) }),
    ("indigo", Accent { accent: Rgb::hex(0x5B5BD6), soft: Rgb::hex(0xEBEBFB), ink: Rgb::hex(0x4040A8) }, Accent { accent: Rgb::hex(0x8B8CF0), soft: Rgb::hex(0x252640), ink: Rgb::hex(0xB7B8F7) }),
    ("coral", Accent { accent: Rgb::hex(0xD9603B), soft: Rgb::hex(0xFBE9E2), ink: Rgb::hex(0xA8441F) }, Accent { accent: Rgb::hex(0xF08A63), soft: Rgb::hex(0x3A2219), ink: Rgb::hex(0xF7B59A) }),
    ("graphite", Accent { accent: Rgb::hex(0x4E5A52), soft: Rgb::hex(0xE8ECE9), ink: Rgb::hex(0x2F3832) }, Accent { accent: Rgb::hex(0xA3ADA6), soft: Rgb::hex(0x262D29), ink: Rgb::hex(0xD3DAD5) }),
];

/// 偏好里的强调色 id → 一套颜色。"system" 且给了系统强调色时由它推导，否则退回默认柠檬绿。
pub fn accent(id: &str, dark: bool, system: Option<Rgb>) -> Accent {
    if id == "system" {
        if let Some(c) = system {
            return derive(c, dark);
        }
    }
    let (_, l, d) = ACCENTS.iter().find(|(i, _, _)| *i == id).unwrap_or(&ACCENTS[0]);
    if dark {
        *d
    } else {
        *l
    }
}

/// 由任意强调色推导一套可读的 accent / soft / ink（跟随系统强调色时用）：
/// 浅色下 accent 压到与白字对比 ≥ 3，ink 再压到与 soft 对比 ≥ 4.5；深色下反过来往亮处调。
pub fn derive(c: Rgb, dark: bool) -> Accent {
    let n = neutral(dark);
    if dark {
        let mut a = c;
        for _ in 0..20 {
            if contrast(a, n.surface) >= 4.0 {
                break;
            }
            a = a.mix(Rgb(255, 255, 255), 0.12);
        }
        let soft = a.mix(n.surface, 0.78);
        let mut ink = a.mix(Rgb(255, 255, 255), 0.35);
        for _ in 0..20 {
            if contrast(ink, soft) >= 4.5 {
                break;
            }
            ink = ink.mix(Rgb(255, 255, 255), 0.15);
        }
        Accent { accent: a, soft, ink }
    } else {
        let mut a = c;
        for _ in 0..20 {
            if contrast(a, Rgb(255, 255, 255)) >= 3.0 {
                break;
            }
            a = a.mix(Rgb(0, 0, 0), 0.1);
        }
        let soft = a.mix(Rgb(255, 255, 255), 0.88);
        let mut ink = a.mix(Rgb(0, 0, 0), 0.25);
        for _ in 0..20 {
            if contrast(ink, soft) >= 4.5 {
                break;
            }
            ink = ink.mix(Rgb(0, 0, 0), 0.15);
        }
        Accent { accent: a, soft, ink }
    }
}

/// 文件类型标签的颜色（§3：PDF 红、文档蓝、表格绿、压缩包琥珀、代码灰紫……）。
pub fn kind_color(category: &str, dark: bool) -> Rgb {
    let (l, d) = match category {
        "pdf" => (0xD1453B, 0xE8746A),
        "doc" => (0x2F6FD0, 0x6EA2F0),
        "sheet" => (0x23935A, 0x4FC386),
        "slide" => (0xD9782A, 0xF0A060),
        "archive" => (0xC08A12, 0xE2B54A),
        "code" => (0x6E6A9E, 0xA6A2D6),
        "image" => (0x2B9BAA, 0x5CC6D3),
        "video" => (0x9B4FC6, 0xC28BE6),
        "audio" => (0xC64F8B, 0xE68BB8),
        "text" => (0x5C685F, 0xA3ADA6),
        _ => (0x7A857D, 0x8B968E),
    };
    Rgb::hex(if dark { d } else { l })
}

/// 品牌色方块（侧栏存储卡片）：按驱动取一组稳定的颜色，未知驱动按 id 散列到一组柔和色。
pub fn brand_color(driver: &str) -> Rgb {
    let known = match driver {
        "baidu" => Some(0x2F6FD0),
        "aliyundrive" | "alipan" => Some(0x6F4BD8),
        "onedrive" => Some(0x1F7FC9),
        "gdrive" => Some(0x2F9E57),
        "dropbox" => Some(0x2B62D9),
        "quark" => Some(0x3E5BF6),
        "uc" => Some(0xE5782A),
        "cloud115" => Some(0x1D74E8),
        "pan123" => Some(0x5B5BD6),
        "tianyi" => Some(0x2F86D6),
        "s3" | "s3_account" => Some(0xC9771A),
        "oss" | "oss_account" => Some(0xD9603B),
        "cos" | "cos_account" => Some(0x1E88C7),
        "azure" => Some(0x2D7DD2),
        "b2" => Some(0xC8463C),
        "webdav" => Some(0x5B6B8C),
        "sftp" | "ftp" => Some(0x4E5A52),
        "smb" => Some(0x6A5F9E),
        "local" => Some(0x5C685F),
        "lemuni" => Some(0x2F9E57),
        _ => None,
    };
    if let Some(v) = known {
        return Rgb::hex(v);
    }
    const SOFT: [u32; 6] = [0x2F9E57, 0x1F7FC9, 0x5B5BD6, 0xD9603B, 0xC27A12, 0x8A4FB8];
    let h = driver.bytes().fold(0u32, |h, b| h.wrapping_mul(31).wrapping_add(b as u32));
    Rgb::hex(SOFT[(h as usize) % SOFT.len()])
}

/// 生成整张样式表。dark：深色；a：当前强调色；compact：紧凑密度。
pub fn css(dark: bool, a: &Accent, compact: bool) -> String {
    let n = neutral(dark);
    let shadow_a = if dark { 0.40 } else { 0.06 };
    let shadow_b = if dark { 0.45 } else { 0.08 };
    let row_pad = if compact { 2 } else { 6 };
    let side_pad = if compact { 6 } else { 9 };
    let card_pad = if compact { 6 } else { 10 };
    let mut s = String::new();
    // 让 GTK 自带控件（选中、开关、焦点框、链接）也跟强调色走
    for (name, v) in [
        ("accent_color", a.ink.css()),
        ("accent_bg_color", a.accent.css()),
        ("accent_fg_color", "#FFFFFF".to_string()),
        ("theme_selected_bg_color", a.accent.css()),
        ("theme_selected_fg_color", "#FFFFFF".to_string()),
        ("window_bg_color", n.win.css()),
        ("window_fg_color", n.fg.css()),
        ("view_bg_color", n.surface.css()),
        ("view_fg_color", n.fg.css()),
        ("headerbar_bg_color", n.win.css()),
        ("theme_bg_color", n.win.css()),
        ("theme_fg_color", n.fg.css()),
        ("theme_base_color", n.surface.css()),
        ("theme_text_color", n.fg.css()),
        ("borders", n.line.css()),
        ("warning_color", n.warn.css()),
        ("error_color", n.danger.css()),
        ("success_color", a.ink.css()),
    ] {
        s.push_str(&format!("@define-color {name} {v};\n"));
    }
    let fg = n.fg.css();
    let fg2 = n.fg2.css();
    let fg3 = n.fg3.css();
    let line = n.line.css();
    let surface = n.surface.css();
    let surface2 = n.surface2.css();
    let win = n.win.css();
    let side = n.side.css();
    let acc = a.accent.css();
    let soft = a.soft.css();
    let ink = a.ink.css();
    let warn = n.warn.css();
    let warn_soft = n.warn_soft.css();
    let danger = n.danger.css();
    let hover = n.surface2.css();
    let sel_row = a.soft.css();
    let skel_a = if dark { n.surface2.mix(n.line, 0.4).css() } else { n.surface2.mix(n.line, 0.5).css() };
    let skel_b = n.surface2.css();
    s.push_str(&format!(
        r#"
window.lmd-main, window.lmd-main > contents {{ background: {win}; color: {fg}; }}
window.lmd-main headerbar {{ background: {win}; box-shadow: none; border-bottom: 1px solid {line}; }}
.lmd-small {{ font-size: smaller; }}
.lmd-num {{ font-feature-settings: "tnum"; }}
.lmd-error-text {{ color: {danger}; }}
.lmd-dim {{ color: {fg2}; }}
.lmd-faint {{ color: {fg3}; }}
.lmd-banner {{ padding: 8px 16px; border-bottom: 1px solid {line}; }}
.lmd-banner.info {{ background: {soft}; color: {ink}; }}
.lmd-banner.warn {{ background: {warn_soft}; color: {warn}; }}
.lmd-banner.error {{ background: {danger_soft}; color: {danger}; }}
.lmd-badge {{ font-size: smaller; font-weight: 600; padding: 0 7px; border-radius: 999px; background: {soft}; color: {ink}; min-height: 18px; }}
.lmd-badge.warn {{ background: {warn_soft}; color: {warn}; }}
.lmd-badge.danger {{ background: {danger_soft}; color: {danger}; }}
.lmd-menuitem {{ padding: 4px 10px; min-height: 24px; border-radius: 8px; }}
.lmd-menuitem label {{ font-weight: normal; }}
.lmd-footer {{ padding: 4px 12px; border-top: 1px solid {line}; }}
.lmd-section-title {{ font-weight: bold; }}
.lmd-addr {{ padding: 2px 8px; border-radius: 8px; background: {surface2}; }}
.lmd-step {{ opacity: 0.5; }}
.lmd-step.current {{ opacity: 1; font-weight: bold; }}
.lmd-preview-text {{ font-family: monospace; }}
.accent {{ color: {ink}; }}
/* GTK 自带控件跟强调色（4.6 的默认主题有些地方不读命名颜色） */
button.suggested-action {{ background: {acc}; color: #FFFFFF; border-color: transparent; box-shadow: none; text-shadow: none; }}
button.suggested-action:hover {{ background: {acc_hover}; }}
button.suggested-action label {{ color: #FFFFFF; }}
button.suggested-action:disabled {{ opacity: 0.45; }}
scale > trough > highlight, scale.horizontal > trough > highlight, scale highlight {{ background-color: {acc}; background-image: none; border-color: {acc}; }}
check:checked, radio:checked {{ background: {acc}; border-color: {acc}; color: #FFFFFF; }}
switch:checked {{ background: {acc}; border-color: {acc}; }}
progressbar progress {{ background: {acc}; border-color: {acc}; }}
selection {{ background: {soft}; color: {ink}; }}

/* 侧栏（§2） */
.lmd-side {{ background: {side}; border-right: 1px solid {line}; }}
.lmd-side list {{ background: transparent; }}
.lmd-side row {{ padding: 0; margin: 1px 10px; border-radius: 12px; background: transparent; }}
.lmd-side row:hover {{ background: {hover}; }}
.lmd-side row:selected {{ background: {sel_row}; color: {ink}; }}
.lmd-side row:selected label {{ color: {ink}; }}
.lmd-side row:selected label.lmd-brand, .lmd-side label.lmd-brand {{ color: #FFFFFF; }}
.lmd-side-group {{ font-size: smaller; font-weight: 600; color: {fg3}; margin: 14px 22px 4px 22px; }}
.lmd-scard {{ padding: {side_pad}px 10px; }}
.lmd-scard-name {{ font-weight: 600; }}
.lmd-scard-sub {{ font-size: smaller; color: {fg2}; }}
.lmd-brand {{ color: #FFFFFF; font-weight: 700; font-size: 12px; }}
.lmd-avatar {{ min-width: 26px; min-height: 26px; border-radius: 999px; background: {soft}; color: {ink}; font-weight: 700; font-size: 11px; }}
.lmd-side levelbar trough {{ min-height: 4px; border-radius: 999px; background: {line}; border: none; padding: 0; }}
.lmd-side levelbar block {{ min-height: 4px; border-radius: 999px; border: none; }}
.lmd-side levelbar block.filled {{ background: {acc}; }}
.lmd-side levelbar.lmd-full block.filled {{ background: {warn}; }}
.lmd-side levelbar block.empty {{ background: transparent; }}
.lmd-add-storage {{ margin: 6px 10px; padding: 8px; border-radius: 12px; border: 1px dashed {line_strong}; color: {fg2}; background: transparent; }}
.lmd-add-storage:hover {{ border-color: {acc}; color: {ink}; background: {soft}; }}
.lmd-activity {{ padding: {side_pad}px 12px; }}
.lmd-sidebar-footer {{ padding: 10px 14px; border-top: 1px solid {line}; }}

/* 主区：标签栏与窗格（§2、§4） */
.lmd-tabs > header {{ background: {win}; border-bottom: 1px solid {line}; box-shadow: none; padding: 4px 8px 0 8px; }}
.lmd-tabs > header tab {{ padding: 4px 6px 4px 12px; margin: 0 2px; border-radius: 8px 8px 0 0; min-height: 28px; color: {fg2}; border: none; box-shadow: none; background: transparent; }}
.lmd-tabs > header tab:hover {{ background: {surface2}; }}
.lmd-tabs > header tab:checked {{ background: {surface}; color: {fg}; box-shadow: inset 0 -2px {acc}; }}
.lmd-tabs > stack {{ background: {surface}; }}
.lmd-tab-close {{ min-width: 20px; min-height: 20px; padding: 0; border-radius: 999px; }}
.lmd-pane {{ background: {surface}; border-top: 2px solid transparent; }}
.lmd-pane.lmd-focused {{ border-top-color: {acc}; }}
.lmd-pane-bar {{ padding: 8px 12px; border-bottom: 1px solid {line}; }}
.lmd-crumb {{ padding: 2px 8px; border-radius: 8px; min-height: 24px; color: {fg2}; }}
.lmd-crumb:hover {{ background: {surface2}; }}
.lmd-crumb.lmd-last {{ background: {surface2}; color: {fg}; font-weight: 600; }}
.lmd-crumb-sep {{ color: {fg3}; }}
.lmd-pane-search {{ border-radius: 999px; background: {surface2}; border: 1px solid transparent; min-height: 28px; }}
.lmd-pane-search:focus-within {{ border-color: {acc}; }}
.lmd-seg {{ background: {surface2}; border-radius: 8px; padding: 2px; }}
.lmd-seg button {{ border-radius: 6px; min-height: 24px; min-width: 28px; padding: 0 6px; background: transparent; box-shadow: none; border: none; }}
.lmd-seg button:checked {{ background: {surface}; color: {ink}; box-shadow: 0 1px 2px {shadow1}; }}
.lmd-size scale trough {{ min-height: 4px; }}
progressbar.lmd-thin trough {{ min-height: 2px; border-radius: 0; background: transparent; border: none; }}
progressbar.lmd-thin progress {{ min-height: 2px; border-radius: 0; background: {acc}; }}
.lmd-status {{ padding: 4px 14px; border-top: 1px solid {line}; color: {fg2}; font-size: smaller; }}

/* 卡片视图（§3） */
gridview.lmd-cards {{ background: {surface}; padding: 12px; }}
gridview.lmd-cards > child {{ padding: 6px; border-radius: 14px; background: transparent; }}
gridview.lmd-cards > child:selected {{ background: transparent; }}
.lmd-card {{ background: {surface}; border: 1px solid {line}; border-radius: 12px; padding: {card_pad}px; }}
.lmd-card:hover {{ box-shadow: 0 1px 2px {shadow1}, 0 8px 24px {shadow2}; border-color: {line_strong}; }}
gridview.lmd-cards > child:selected .lmd-card {{ background: {soft}; border-color: {acc}; }}
gridview.lmd-cards > child:selected .lmd-card-name {{ color: {ink}; }}
.lmd-thumb {{ background: {surface2}; border-radius: 8px; }}
.lmd-card-name {{ font-weight: 600; margin-top: 8px; }}
.lmd-card-meta {{ color: {fg2}; font-size: smaller; }}
.lmd-card-actions {{ opacity: 0; margin: 6px; }}
.lmd-card:hover .lmd-card-actions {{ opacity: 1; }}
.lmd-card-actions button {{ min-width: 26px; min-height: 26px; padding: 0; border-radius: 8px; background: {surface}; box-shadow: 0 1px 2px {shadow2}; }}
.lmd-tag {{ border-radius: 8px; padding: 6px 4px; color: #FFFFFF; font-weight: 700; font-size: 11px; }}
.lmd-tag-page {{ background: {surface}; border: 1px solid {line}; border-radius: 6px 14px 6px 6px; }}

/* 列表视图（§3） */
columnview.lmd-list, columnview.lmd-list > listview {{ background: {surface}; }}
columnview.lmd-list > header > button {{ padding: 6px 10px; color: {fg2}; font-weight: 600; font-size: smaller; background: {surface}; border-bottom: 1px solid {line}; border-right: none; box-shadow: none; }}
columnview.lmd-list > listview > row {{ padding: {row_pad}px 0; border-radius: 0; }}
columnview.lmd-list > listview > row:nth-child(even) {{ background: {zebra}; }}
columnview.lmd-list > listview > row:hover {{ background: {surface2}; }}
columnview.lmd-list > listview > row:selected {{ background: {soft}; color: {ink}; }}
columnview.lmd-list > listview > row:selected label {{ color: {ink}; }}
columnview.lmd-list > listview > row > cell {{ padding: 0 10px; }}

/* 骨架、空状态（§6） */
@keyframes lmd-pulse {{ from {{ background: {skel_a}; }} to {{ background: {skel_b}; }} }}
.lmd-skel {{ background: {skel_a}; border-radius: 8px; animation: lmd-pulse 0.9s ease-in-out infinite alternate; }}
.lmd-skel-card {{ border: 1px solid {line}; border-radius: 12px; padding: 10px; }}
.lmd-state-title {{ font-size: 15px; font-weight: 600; }}
.lmd-state-art {{ background: {soft}; color: {ink}; border-radius: 999px; min-width: 72px; min-height: 72px; }}
.lmd-state-art.warn {{ background: {warn_soft}; color: {warn}; }}
.lmd-state-art.danger {{ background: {danger_soft}; color: {danger}; }}

/* 传输浮层（§2） */
.lmd-float {{ background: {surface}; border: 1px solid {line}; border-radius: 12px; padding: 10px 12px; margin: 16px; box-shadow: 0 1px 2px {shadow1}, 0 8px 24px {shadow2}; }}
.lmd-float progressbar trough {{ min-height: 4px; border-radius: 999px; }}
.lmd-float progressbar progress {{ min-height: 4px; border-radius: 999px; background: {acc}; }}
.lmd-toast {{ background: {fg}; color: {surface}; border-radius: 999px; padding: 6px 14px; margin: 16px; }}

/* 设置 → 外观（§5） */
.lmd-swatch {{ min-width: 28px; min-height: 28px; border-radius: 999px; padding: 0; border: 2px solid transparent; }}
.lmd-swatch:checked {{ border-color: {fg}; }}
.lmd-swatch-system {{ background: linear-gradient(135deg, #2F9E57, #1F7FC9 40%, #5B5BD6 70%, #D9603B); }}
.lmd-choice-card {{ border: 1px solid {line}; border-radius: 12px; padding: 10px; background: {surface}; }}
.lmd-choice-card:checked {{ border-color: {acc}; background: {soft}; color: {ink}; }}
.lmd-card.lmd-card-selected {{ background: {soft}; border-color: {acc}; }}
.lmd-card.lmd-card-selected .lmd-card-name {{ color: {ink}; }}
.lmd-preview-row {{ padding: {row_pad}px 8px; margin-top: 2px; border-radius: 8px; }}
.lmd-preview-row-selected {{ background: {soft}; color: {ink}; }}
.lmd-preview-pane {{ background: {win}; border: 1px solid {line}; border-radius: 16px; padding: 12px; }}

/* 打开分享链接（spec §8.4） */
.lmd-share-head {{ background: {surface2}; border-radius: 12px; padding: 12px; }}
.lmd-share-tree {{ background: {surface}; border: 1px solid {line}; border-radius: 12px; }}

/* 访问链接与我的分享（spec §8.5） */
.lmd-badge.muted {{ background: {surface2}; color: {fg2}; }}
.lmd-note-warn {{ background: {warn_soft}; color: {warn}; border-radius: 8px; padding: 8px 10px; }}
.lmd-qr {{ background: #FFFFFF; border-radius: 8px; padding: 6px; border: 1px solid {line}; }}
.lmd-share-tree list {{ background: transparent; }}
.lmd-share-tree row {{ padding: {row_pad}px 8px; border-radius: 0; }}
.lmd-share-tree row:hover {{ background: {surface2}; }}
.lmd-share-tree row button.flat.lmd-expander {{ min-height: 20px; min-width: 20px; padding: 0; margin: 0; }}
.lmd-share-bar {{ padding: 6px 10px; border-bottom: 1px solid {line}; }}
.lmd-share-more {{ color: {ink}; }}
.lmd-note {{ border-radius: 8px; padding: 8px 12px; }}
.lmd-note.info {{ background: {soft}; color: {ink}; }}
.lmd-note.warn {{ background: {warn_soft}; color: {warn}; }}
.lmd-note.warn label, .lmd-note.info label {{ color: inherit; }}
"#,
        danger_soft = n.danger.mix(n.surface, if dark { 0.80 } else { 0.88 }).css(),
        line_strong = n.line.mix(n.fg3, 0.35).css(),
        shadow1 = Rgb(0, 0, 0).alpha(shadow_a),
        shadow2 = Rgb(0, 0, 0).alpha(shadow_b),
        zebra = n.surface.mix(n.surface2, 0.5).css(),
        acc_hover = a.accent.mix(if dark { Rgb(255, 255, 255) } else { Rgb(0, 0, 0) }, 0.08).css(),
    ));
    // 每种文件类型标签与强调色样式类
    for cat in ["pdf", "doc", "sheet", "slide", "archive", "code", "image", "video", "audio", "text", "other"] {
        s.push_str(&format!(".lmd-tag.k-{cat} {{ background: {}; }}\n", kind_color(cat, dark).css()));
    }
    for (id, l, d) in ACCENTS.iter() {
        let c = if dark { d.accent } else { l.accent };
        s.push_str(&format!(".lmd-swatch.s-{id} {{ background: {}; }}\n", c.css()));
    }
    s
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn accents_are_readable() {
        for (id, l, d) in ACCENTS.iter() {
            // 选中文字（ink）在选中底色（soft）与卡片底色上都要可读
            assert!(contrast(l.ink, l.soft) >= 4.5, "{id} 浅色 ink/soft {}", contrast(l.ink, l.soft));
            assert!(contrast(d.ink, d.soft) >= 4.5, "{id} 深色 ink/soft {}", contrast(d.ink, d.soft));
            assert!(contrast(l.ink, LIGHT.surface) >= 4.5, "{id} 浅色 ink/surface");
            assert!(contrast(d.ink, DARK.surface) >= 4.5, "{id} 深色 ink/surface");
            // 强调色本身用于图形与细线：与底色至少 3:1
            assert!(contrast(l.accent, LIGHT.surface) >= 3.0, "{id} 浅色 accent");
            assert!(contrast(d.accent, DARK.surface) >= 3.0, "{id} 深色 accent");
        }
    }

    #[test]
    fn derived_system_accent_is_readable() {
        for c in [Rgb::hex(0xFFD60A), Rgb::hex(0x0A84FF), Rgb::hex(0x30D158), Rgb::hex(0x111111), Rgb::hex(0xEEEEEE)] {
            for dark in [false, true] {
                let a = derive(c, dark);
                assert!(contrast(a.ink, a.soft) >= 4.5, "{c:?} dark={dark}");
            }
        }
        assert_eq!(accent("system", false, None), ACCENTS[0].1);
        assert_eq!(accent("ocean", true, None), ACCENTS[1].2);
        assert_eq!(accent("nope", false, None), ACCENTS[0].1);
    }

    #[test]
    fn css_has_tokens() {
        let c = css(false, &ACCENTS[0].1, false);
        assert!(c.contains("#2F9E57"));
        assert!(c.contains("#F8FAF8"));
        assert!(!c.contains("{{"));
        let d = css(true, &ACCENTS[0].2, true);
        assert!(d.contains("#161B18"));
        assert!(d.contains(".lmd-tag.k-pdf"));
    }
}
