namespace LemuniDrive;

/// <summary>一个可选的播放源：原文件（id 为 original，界面显示「原画」）或网盘转码的一档 HLS</summary>
internal sealed class PlaySource
{
    public string Id = "";
    public string Label = "";
    public string Url = "";
    public bool IsOriginal;
}

/// <summary>POST /fs/play 的结果整理成界面要用的样子（docs/spec.md §15.6）</summary>
internal sealed class PlayInfo
{
    public string Name = "";
    public bool IsAudio;
    /// <summary>原画在前，然后是网盘转码的各档（从高到低）；没有地址的不列</summary>
    public List<PlaySource> Sources = new();
    /// <summary>网盘给的默认清晰度 ID（streams 里的 default）</summary>
    public string DefaultStream = "";
    /// <summary>网盘还在转码，稍后再取会有转码流</summary>
    public bool Transcoding;
    public PlayTier OriginalTier;

    public PlaySource? Original => Sources.FirstOrDefault(s => s.IsOriginal);
    public IEnumerable<PlaySource> Streams => Sources.Where(s => !s.IsOriginal);
}

/// <summary>原文件能不能用本机播放器（WebView2 里的 Chromium 媒体栈）直接播</summary>
internal enum PlayTier
{
    /// <summary>不能直接播</summary>
    No,
    /// <summary>容器能打开，但常见编码（HEVC、AC3、DTS）不一定能解：有转码流时优先用转码流</summary>
    Maybe,
    /// <summary>能直接播</summary>
    Yes,
}

/// <summary>在线播放的选流规则（纯逻辑，有单元测试）</summary>
internal static class PlayLogic
{
    public const string OriginalId = "original";

    // WebView2（Chromium，带 H.264 / AAC 等专有编码）能直接播的格式
    private static readonly HashSet<string> NativeExts = new(StringComparer.Ordinal)
    {
        "mp4", "m4v", "mov", "webm", "ogv",
        "mp3", "m4a", "aac", "wav", "flac", "ogg", "oga", "opus", "weba",
    };

    // 容器 Chromium 能打开、但里面的编码经常不支持
    private static readonly HashSet<string> MaybeExts = new(StringComparer.Ordinal) { "mkv" };

    /// <summary>是否音视频文件（双击打开播放窗口、右键「在线播放」）</summary>
    public static bool IsMedia(string name, bool isDir) => !isDir && Browse.FileKind(name, false) is "video" or "audio";

    public static bool IsAudio(string name) => Browse.FileKind(name, false) == "audio";

    public static PlayTier TierOf(string name)
    {
        var ext = Browse.Ext(name);
        if (NativeExts.Contains(ext)) return PlayTier.Yes;
        if (MaybeExts.Contains(ext)) return PlayTier.Maybe;
        return PlayTier.No;
    }

    /// <summary>
    /// 播放地址：serverBase 为空（本机守护进程）时用 url（守护进程 127.0.0.1 播放端口上的绝对地址）；
    /// 管理远程服务器时用 path 拼在服务器对外地址后面（url 是服务器自己的 127.0.0.1，本机用不了）。
    /// </summary>
    public static string Resolve(JObj u, string? serverBase)
    {
        if (string.IsNullOrEmpty(serverBase)) return u.Str("url");
        var p = u.Str("path");
        if (p.Length == 0) return "";
        return serverBase!.TrimEnd('/') + "/" + p.TrimStart('/');
    }

    public static PlayInfo Parse(JObj r, string name, string? serverBase)
    {
        var info = new PlayInfo
        {
            Name = r.Str("name", name),
            DefaultStream = r.Str("default"),
            Transcoding = r.Bool("transcoding"),
        };
        info.IsAudio = IsAudio(info.Name);
        info.OriginalTier = TierOf(info.Name);
        if (r.Obj("original") is { } o && Resolve(o, serverBase) is { Length: > 0 } ou)
            info.Sources.Add(new PlaySource { Id = OriginalId, Url = ou, IsOriginal = true });
        foreach (var s in r.ArrOrEmpty("streams").Objs())
        {
            var url = Resolve(s, serverBase);
            if (url.Length == 0 || s.Str("id").Length == 0) continue;
            info.Sources.Add(new PlaySource { Id = s.Str("id"), Label = s.Str("label", s.Str("id")), Url = url });
        }
        if (info.DefaultStream.Length > 0 && info.Streams.All(s => s.Id != info.DefaultStream)) info.DefaultStream = "";
        if (info.DefaultStream.Length == 0) info.DefaultStream = info.Streams.FirstOrDefault()?.Id ?? "";
        return info;
    }

    /// <summary>
    /// 默认播放哪一个（docs/spec.md §15.6）：原文件格式能直接播时用原画；否则用网盘转码流的默认档（hls 为本机能否播 HLS：WebView2 原生或内置 hls.js）；
    /// 容器能打开但编码不一定支持（mkv）时，有转码流用转码流，没有再试原画。都没有返回 null（界面提示「这个格式不能在线播放」）。
    /// </summary>
    public static string? Choose(PlayInfo info, bool hls)
    {
        var hasOriginal = info.Original != null;
        if (hasOriginal && info.OriginalTier == PlayTier.Yes) return OriginalId;
        if (hls && info.DefaultStream.Length > 0) return info.DefaultStream;
        if (hasOriginal && info.OriginalTier == PlayTier.Maybe) return OriginalId;
        return null;
    }
}
