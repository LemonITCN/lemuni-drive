using System.Globalization;

namespace LemuniDrive;

/// <summary>
/// 文件菜单里「生成访问链接 / 导出访问链接 / 分享」出不出现（docs/spec.md §8.5 第 1、4 条）：按路径所在存储的驱动在 /drivers 里声明的
/// links（share、public_link）决定。远程服务器下的存储（/服务器/存储/…）按它在服务器那边的驱动 ID 查同一张驱动表。
/// 驱动表里没有任何驱动带 links 字段（旧版内核）时保持原来的行为：「分享…」总显示，访问链接不显示。
/// </summary>
internal static class LinkCaps
{
    public const string Share = "share";
    public const string Public = "public_link";

    /// <summary>存储根目录（/名称 或 /服务器/名称）→ 驱动 ID；界面线程读写</summary>
    public static readonly Dictionary<string, string> StorageDrivers = new(StringComparer.Ordinal);

    /// <summary>记下一个目录列表里的存储条目（根目录、远程服务器目录）的驱动</summary>
    public static void Note(string dir, IEnumerable<JObj> entries)
    {
        foreach (var e in entries)
        {
            if (e.Str("kind") != "storage" || e.Str("driver").Length == 0) continue;
            var p = e.Str("path");
            if (p.Length == 0) p = UPath.Join(dir, e.Str("name"));
            StorageDrivers[p] = e.Str("driver");
        }
    }

    /// <summary>路径所在存储的驱动（最长前缀）；不知道时为 null</summary>
    public static string? DriverOf(string path)
    {
        string? best = null, drv = null;
        foreach (var kv in StorageDrivers)
            if ((path == kv.Key || path.StartsWith(kv.Key + "/", StringComparison.Ordinal)) && (best == null || kv.Key.Length > best.Length))
            {
                best = kv.Key;
                drv = kv.Value;
            }
        return drv;
    }

    /// <summary>驱动表带链接能力声明（新内核：声明了 links 的驱动至少有一个）</summary>
    public static bool Declared(IEnumerable<JObj> drivers) => drivers.Any(d => d.Has("links"));

    public static bool DriverHas(IEnumerable<JObj> drivers, string driver, string cap) =>
        drivers.FirstOrDefault(d => d.Str("id") == driver) is { } d && d.Strs("links").Contains(cap);

    /// <summary>某个路径上的入口：Share 为「分享…」，Public 为访问链接（文件「生成」、目录「导出」）</summary>
    public static (bool Share, bool Public) For(string path, IReadOnlyCollection<JObj> drivers)
    {
        if (!Declared(drivers)) return (true, false);
        var drv = DriverOf(path);
        if (drv == null) return (false, false);
        return (DriverHas(drivers, drv, Share), DriverHas(drivers, drv, Public));
    }

    /// <summary>
    /// 「我的分享」入口：本机（或正在管理的服务器上）存在驱动声明了 share 的存储时才显示。GET /shares 只遍历这些存储
    /// （远程服务器的存储不在内），所以只看根目录里 kind=storage 的条目；旧版内核不显示。
    /// </summary>
    public static bool AnyShareStorage(IEnumerable<JObj> roots, IReadOnlyCollection<JObj> drivers) =>
        Declared(drivers) && roots.Any(e => e.Str("kind") == "storage" && e.Str("status") != "disabled" && DriverHas(drivers, e.Str("driver"), Share));
}

/// <summary>访问链接对话框的纯逻辑：有效期档位、自定义有效期、默认链接类型、域名类别、导出响应头</summary>
internal static class LinkLogic
{
    public const long Minute = 60, Hour = 3600, Day = 86400;

    /// <summary>常用档位（秒）：10 分钟、30 分钟、1 小时、2 小时、12 小时、1 天、7 天、30 天、1 年</summary>
    public static readonly long[] Presets = { 10 * Minute, 30 * Minute, Hour, 2 * Hour, 12 * Hour, Day, 7 * Day, 30 * Day, 365 * Day };

    public const long DefaultExpiry = Hour;

    /// <summary>不超过上限的档位（max 为 0 表示不限）</summary>
    public static List<long> AllowedPresets(long max) => Presets.Where(s => max <= 0 || s <= max).ToList();

    /// <summary>档位的文案键</summary>
    public static string PresetKey(long s) => s switch
    {
        10 * Minute => "link.exp_10m",
        30 * Minute => "link.exp_30m",
        Hour => "link.exp_1h",
        2 * Hour => "link.exp_2h",
        12 * Hour => "link.exp_12h",
        Day => "link.exp_1d",
        7 * Day => "link.exp_7d",
        30 * Day => "link.exp_30d",
        365 * Day => "link.exp_1y",
        _ => "",
    };

    /// <summary>自定义有效期：数字 + 单位（m / h / d）→ 秒；不是正整数或太大时为 0</summary>
    public static long CustomSeconds(string number, string unit)
    {
        if (!long.TryParse(number.Trim(), NumberStyles.None, CultureInfo.InvariantCulture, out var n) || n <= 0) return 0;
        var mul = unit switch { "d" => Day, "h" => Hour, _ => Minute };
        if (n > long.MaxValue / mul / 1000) return 0;
        return n * mul;
    }

    /// <summary>有效期校验：null 为可以；否则 "invalid"（不是正数）或 "too_long"（超过上限）</summary>
    public static string? Validate(long seconds, long max)
    {
        if (seconds <= 0) return "invalid";
        if (max > 0 && seconds > max) return "too_long";
        return null;
    }

    /// <summary>
    /// 有效期选择（记在本机偏好里的字符串）：档位为秒数（"3600"）；自定义为 "c:数字:单位"（"c:40:m"）。
    /// </summary>
    public readonly struct Choice
    {
        public readonly long Preset;
        public readonly string Number;
        public readonly string Unit;
        public bool Custom => Preset == 0;

        public Choice(long preset, string number = "", string unit = "m")
        {
            Preset = preset;
            Number = number;
            Unit = unit is "m" or "h" or "d" ? unit : "m";
        }

        public long Seconds => Custom ? CustomSeconds(Number, Unit) : Preset;
        public override string ToString() => Custom ? $"c:{Number}:{Unit}" : Preset.ToString(CultureInfo.InvariantCulture);

        public static Choice Parse(string s)
        {
            if (s.StartsWith("c:", StringComparison.Ordinal))
            {
                var parts = s.Split(':');
                return new Choice(0, parts.Length > 1 ? parts[1] : "", parts.Length > 2 ? parts[2] : "m");
            }
            return long.TryParse(s, NumberStyles.None, CultureInfo.InvariantCulture, out var n) && n > 0 ? new Choice(n) : new Choice(DefaultExpiry);
        }
    }

    /// <summary>
    /// 打开对话框时的有效期：记住的档位在允许范围内就用它（自定义的照样恢复，超限时生成前会提示）；否则 1 小时，
    /// 1 小时也超限时取允许的最长档位。
    /// </summary>
    public static Choice Initial(string remembered, long max)
    {
        var c = remembered.Length > 0 ? Choice.Parse(remembered) : new Choice(DefaultExpiry);
        var allowed = AllowedPresets(max);
        if (c.Custom) return c;
        if (allowed.Contains(c.Preset)) return c;
        if (allowed.Contains(DefaultExpiry)) return new Choice(DefaultExpiry);
        return allowed.Count > 0 ? new Choice(allowed[allowed.Count - 1]) : new Choice(0, (max / Minute).ToString(CultureInfo.InvariantCulture), "m");
    }

    /// <summary>默认链接类型：公共读 → 不带签名；私有读或未知 → 带签名（默认域名不能签名时只能不带签名）</summary>
    public static bool DefaultSigned(bool? isPublic, bool signable) => signable && isPublic != true;

    /// <summary>info.public：true / false / null（判断不了）</summary>
    public static bool? PublicOf(JObj info) => info["public"] is bool b ? b : null;

    /// <summary>默认选中的域名（default 标记，没有时第一个）</summary>
    public static JObj? DefaultDomain(JObj info)
    {
        var list = info.ArrOrEmpty("domains").Objs().ToList();
        return list.FirstOrDefault(d => d.Bool("default")) ?? list.FirstOrDefault();
    }

    /// <summary>域名类别的文案键</summary>
    public static string KindKey(string kind) => kind switch
    {
        "default" => "link.kind_default",
        "accelerate" => "link.kind_accelerate",
        "custom_origin" => "link.kind_custom_origin",
        "website" => "link.kind_website",
        "cdn" => "link.kind_cdn",
        "manual" => "link.kind_manual",
        _ => "",
    };

    /// <summary>上限换成「7 天」「12 小时」「90 分钟」这样的说法：(数值, 单位 d / h / m)</summary>
    public static (long N, string Unit) Human(long seconds)
    {
        if (seconds >= Day && seconds % Day == 0) return (seconds / Day, "d");
        if (seconds >= Hour && seconds % Hour == 0) return (seconds / Hour, "h");
        return (Math.Max(1, seconds / Minute), "m");
    }

    /// <summary>导出的响应头：X-Lemuni-Truncated、X-Lemuni-Count（没有时 -1）</summary>
    public static (bool Truncated, long Count) ExportHeaders(Func<string, string> header)
    {
        var t = header("X-Lemuni-Truncated").Trim().Equals("true", StringComparison.OrdinalIgnoreCase);
        var c = long.TryParse(header("X-Lemuni-Count").Trim(), NumberStyles.None, CultureInfo.InvariantCulture, out var n) ? n : -1;
        return (t, c);
    }

    /// <summary>导出的默认文件名：&lt;目录名&gt;-links.txt / .csv（与内核的 Content-Disposition 一致）</summary>
    public static string ExportFileName(string dir, string format)
    {
        var name = UPath.Base(dir);
        if (name.Length == 0) name = "links";
        // Windows 文件名不能含 \ / : * ? " < > | 与控制字符（按 Windows 的规则写死，单元测试在任意系统上结果一致）
        name = new string(name.Select(c => c < 32 || "\\/:*?\"<>|".IndexOf(c) >= 0 ? '_' : c).ToArray());
        return name + "-links." + (format == "csv" ? "csv" : "txt");
    }
}

/// <summary>「我的分享」（docs/spec.md §8.5 第 4 条）的纯逻辑</summary>
internal static class MyShares
{
    /// <summary>名称：第一个路径的文件名，多项时「等 N 项」</summary>
    public static string Name(JObj share)
    {
        var paths = share.Strs("paths");
        if (paths.Count == 0) return share.Str("id");
        var first = UPath.Base(paths[0]);
        return paths.Count > 1 ? L.T("myshares.name_more", "name", first, "n", paths.Count) : first;
    }

    /// <summary>永久有效（没有过期时间；Go 的零值时间也算）</summary>
    public static bool Permanent(JObj share) => Fmt.Time(share["expires"]) == null;

    /// <summary>复制的文字：「链接：… 提取码：…」（没有提取码时只有链接）</summary>
    public static string CopyText(JObj share)
    {
        var url = share.Str("url");
        var pw = share.Str("password");
        return pw.Length > 0 ? L.T("myshares.copy_text_pw", "url", url, "pw", pw) : L.T("myshares.copy_text", "url", url);
    }

    /// <summary>按创建时间倒序（没有时间的在后），同一时间按存储、名称</summary>
    public static List<JObj> Sorted(IEnumerable<JObj> items) => items
        .OrderByDescending(s => Fmt.Time(s["created"]) ?? DateTime.MinValue)
        .ThenBy(s => s.Str("storage"), StringComparer.CurrentCultureIgnoreCase)
        .ThenBy(Name, StringComparer.CurrentCultureIgnoreCase)
        .ToList();
}
