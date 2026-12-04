//! 二维码：qrcodegen 生成模块矩阵，界面自己画（白底黑码，深色外观下也要能扫）。

use qrcodegen::{QrCode, QrCodeEcc};

/// 模块矩阵（true 为黑），边长 size；内容过长或为空时返回 None。
pub struct Matrix {
    pub size: i32,
    modules: Vec<bool>,
}

impl Matrix {
    pub fn get(&self, x: i32, y: i32) -> bool {
        x >= 0 && y >= 0 && x < self.size && y < self.size && self.modules[(y * self.size + x) as usize]
    }
}

pub fn encode(text: &str) -> Option<Matrix> {
    if text.is_empty() {
        return None;
    }
    let q = QrCode::encode_text(text, QrCodeEcc::Medium).ok()?;
    let size = q.size();
    let mut modules = Vec::with_capacity((size * size) as usize);
    for y in 0..size {
        for x in 0..size {
            modules.push(q.get_module(x, y));
        }
    }
    Some(Matrix { size, modules })
}

#[cfg(test)]
mod tests {
    #[test]
    fn encodes() {
        let m = super::encode("otpauth://totp/LemuniDrive:admin?secret=JBSWY3DPEHPK3PXP").unwrap();
        assert!(m.size >= 21);
        // 左上角定位图案
        assert!(m.get(0, 0) && m.get(6, 0) && !m.get(1, 1) && m.get(2, 2));
        assert!(super::encode("").is_none());
    }
}
