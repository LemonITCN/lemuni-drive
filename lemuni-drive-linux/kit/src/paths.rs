//! 统一路径（spec §7）：`/存储名/目录/文件`，根为 `/`。

pub fn join(dir: &str, name: &str) -> String {
    if dir == "/" || dir.is_empty() {
        format!("/{name}")
    } else {
        format!("{}/{name}", dir.trim_end_matches('/'))
    }
}

pub fn parent(p: &str) -> String {
    if p == "/" {
        return "/".into();
    }
    match p.trim_end_matches('/').rfind('/') {
        Some(0) | None => "/".into(),
        Some(i) => p[..i].to_string(),
    }
}

pub fn base(p: &str) -> String {
    if p == "/" {
        return "/".into();
    }
    p.trim_end_matches('/').rsplit('/').next().unwrap_or("").to_string()
}

pub fn components(p: &str) -> Vec<String> {
    p.split('/').filter(|s| !s.is_empty()).map(String::from).collect()
}

/// 文件扩展名（小写，不含点）。
pub fn ext(name: &str) -> String {
    match name.rfind('.') {
        Some(i) if i > 0 => name[i + 1..].to_lowercase(),
        _ => String::new(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn basics() {
        assert_eq!(join("/", "a"), "/a");
        assert_eq!(join("/a", "b"), "/a/b");
        assert_eq!(parent("/a/b"), "/a");
        assert_eq!(parent("/a"), "/");
        assert_eq!(parent("/"), "/");
        assert_eq!(base("/a/b.txt"), "b.txt");
        assert_eq!(components("/a/b/"), vec!["a", "b"]);
        assert_eq!(ext("x.TAR.GZ"), "gz");
        assert_eq!(ext(".bashrc"), "");
    }
}
