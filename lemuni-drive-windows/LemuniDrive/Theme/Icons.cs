namespace LemuniDrive;

/// <summary>
/// 图标名 → Segoe Fluent Icons / Segoe MDL2 Assets 码位（两者码位相同；Windows 10 1709 自带 MDL2）。
/// 名字与 Web 界面的图标语义一致（docs/desktop.md §1）。没有登记的名字显示为空，自测报告列出。
/// </summary>
internal static class Icons
{
    public static readonly HashSet<string> Missing = new(StringComparer.Ordinal);

    private static readonly Dictionary<string, int> Map = new(StringComparer.Ordinal)
    {
        // 导航
        ["files"] = 0xE8B7, ["folder"] = 0xE8B7, ["folder-open"] = 0xE838, ["transfers"] = 0xE8AB, ["trash"] = 0xE74D, ["jobs"] = 0xE823,
        ["storages"] = 0xE753, ["cloud"] = 0xE753, ["mounts"] = 0xEDA2, ["drive"] = 0xEDA2, ["remotes"] = 0xE968, ["server"] = 0xE968,
        ["users"] = 0xE716, ["user"] = 0xE77B, ["tokens"] = 0xE8D7, ["key"] = 0xE8D7, ["audit"] = 0xE81C, ["settings"] = 0xE713,
        ["about"] = 0xE946, ["info"] = 0xE946, ["help"] = 0xE897, ["globe"] = 0xE774,
        // 动作
        ["add"] = 0xE710, ["close"] = 0xE711, ["more"] = 0xE712, ["search"] = 0xE721, ["refresh"] = 0xE72C, ["back"] = 0xE72B,
        ["forward"] = 0xE72A, ["up"] = 0xE74A, ["down"] = 0xE74B, ["delete"] = 0xE74D, ["copy"] = 0xE8C8, ["rename"] = 0xE8AC,
        ["new-folder"] = 0xE8F4, ["upload"] = 0xE898, ["download"] = 0xE896, ["sync"] = 0xE895, ["share"] = 0xE72D, ["link"] = 0xE71B,
        ["open"] = 0xE8E5, ["open-external"] = 0xE8A7, ["edit"] = 0xE70F, ["save"] = 0xE74E, ["cancel"] = 0xE711, ["retry"] = 0xE72C,
        ["play"] = 0xE768, ["pause"] = 0xE769, ["stop"] = 0xE71A, ["pin"] = 0xE718, ["unpin"] = 0xE77A, ["filter"] = 0xE71C,
        ["sort"] = 0xE8CB, ["list"] = 0xE8FD, ["grid"] = 0xE80A, ["check"] = 0xE73E, ["move"] = 0xE8DE, ["export"] = 0xEDE1,
        ["power"] = 0xE7E8, ["lock"] = 0xE72E, ["unlock"] = 0xE785, ["qr"] = 0xED14, ["preview"] = 0xE7B3, ["view"] = 0xE7B3,
        ["chevron-right"] = 0xE76C, ["chevron-down"] = 0xE70D, ["chevron-left"] = 0xE76B,
        // 状态
        ["warning"] = 0xE7BA, ["error"] = 0xE783, ["success"] = 0xE73E, ["shield"] = 0xEA18, ["history"] = 0xE81C, ["clock"] = 0xE823,
        // 文件类型
        ["file"] = 0xE7C3, ["doc"] = 0xE8A5, ["image"] = 0xEB9F, ["video"] = 0xE714, ["audio"] = 0xE8D6, ["code"] = 0xE943,
        ["archive"] = 0xE7B8, ["pdf"] = 0xEA90, ["table"] = 0xE80A,
    };

    public static string Glyph(string name)
    {
        if (Map.TryGetValue(name, out var cp)) return char.ConvertFromUtf32(cp);
        lock (Missing) Missing.Add(name);
        return "";
    }

    /// <summary>按文件名推断图标</summary>
    public static string ForFile(string name, bool dir)
    {
        if (dir) return "folder";
        var ext = IOPath.GetExtension(name).ToLowerInvariant();
        return ext switch
        {
            ".png" or ".jpg" or ".jpeg" or ".gif" or ".bmp" or ".webp" or ".heic" or ".svg" or ".tif" or ".tiff" => "image",
            ".mp4" or ".mov" or ".mkv" or ".avi" or ".wmv" or ".webm" or ".m4v" => "video",
            ".mp3" or ".wav" or ".flac" or ".aac" or ".m4a" or ".ogg" => "audio",
            ".zip" or ".7z" or ".rar" or ".tar" or ".gz" or ".bz2" or ".xz" or ".zst" => "archive",
            ".pdf" => "pdf",
            ".go" or ".cs" or ".js" or ".ts" or ".py" or ".rs" or ".swift" or ".java" or ".c" or ".cpp" or ".h" or ".sh" or ".ps1" or ".json" or ".yaml" or ".yml" or ".toml" or ".xml" or ".html" or ".css" or ".sql" => "code",
            ".md" or ".txt" or ".doc" or ".docx" or ".rtf" or ".odt" or ".csv" or ".xls" or ".xlsx" or ".ppt" or ".pptx" or ".key" => "doc",
            _ => "file",
        };
    }
}
