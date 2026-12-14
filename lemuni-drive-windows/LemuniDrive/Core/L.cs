using System.Globalization;
using System.Text;

namespace LemuniDrive;

/// <summary>
/// 界面文案（中英文，docs/desktop.md §1）：StringTable.Zh / En（与 macOS 客户端同一套键）加上 Windows 专有的 WinZh / WinEn。
/// 占位符 {name} 由 L.T 替换：L.T("files.count", "n", 12)。键在两种语言里都必须有，自测的 report.json 列出缺失与未登记的键。
/// </summary>
internal static class L
{
    public static string Lang = "zh-CN";
    /// <summary>运行时用到但表里没有的键（自测报告用）</summary>
    public static readonly HashSet<string> Unknown = new(StringComparer.Ordinal);
    public static readonly Observable Changed = new();

    private static Dictionary<string, string>? zh, en;

    public static bool IsZh => Lang == "zh-CN";

    /// <summary>偏好里的语言（system / zh-CN / en）换算成实际语言</summary>
    public static string Resolve(string pref) => pref switch
    {
        "zh-CN" or "en" => pref,
        _ => CultureInfo.CurrentUICulture.Name.StartsWith("zh", StringComparison.OrdinalIgnoreCase) ? "zh-CN" : "en",
    };

    public static void Set(string lang)
    {
        Lang = lang == "zh-CN" ? "zh-CN" : "en";
        Changed.Notify();
    }

    public static Dictionary<string, string> Zh => zh ??= Merge(Merge(Merge(StringTable.Zh, StringTable.WinZh), StringTable.ShareZh), StringTable.LinksZh);
    public static Dictionary<string, string> En => en ??= Merge(Merge(Merge(StringTable.En, StringTable.WinEn), StringTable.ShareEn), StringTable.LinksEn);

    private static Dictionary<string, string> Merge(Dictionary<string, string> a, Dictionary<string, string> b)
    {
        var m = new Dictionary<string, string>(a, StringComparer.Ordinal);
        foreach (var kv in b) m[kv.Key] = kv.Value;
        return m;
    }

    public static Dictionary<string, string> Table => IsZh ? Zh : En;

    /// <summary>两种语言的键差异（自测报告用）：语言 → 缺少的键</summary>
    public static Dictionary<string, List<string>> MissingKeys()
    {
        var zk = new HashSet<string>(Zh.Keys);
        var ek = new HashSet<string>(En.Keys);
        return new Dictionary<string, List<string>>
        {
            ["zh-CN"] = ek.Where(k => !zk.Contains(k)).OrderBy(k => k, StringComparer.Ordinal).ToList(),
            ["en"] = zk.Where(k => !ek.Contains(k)).OrderBy(k => k, StringComparer.Ordinal).ToList(),
        };
    }

    public static bool Has(string key) => Table.ContainsKey(key);

    /// <summary>取文案并替换占位符；kv 为名称、值交替</summary>
    public static string T(string key, params object?[] kv)
    {
        if (!Table.TryGetValue(key, out var s))
        {
            lock (Unknown) Unknown.Add(key);
            s = Zh.TryGetValue(key, out var z) ? z : key;
        }
        return kv.Length == 0 ? s : Format(s, kv);
    }

    public static string Format(string s, params object?[] kv)
    {
        if (kv.Length < 2 || s.IndexOf('{') < 0) return s;
        var sb = new StringBuilder(s);
        for (var i = 0; i + 1 < kv.Length; i += 2)
        {
            var v = kv[i + 1] switch
            {
                null => "",
                double d => Json.FormatNumber(d),
                IFormattable f => f.ToString(null, CultureInfo.InvariantCulture),
                var o => o.ToString() ?? "",
            };
            sb.Replace("{" + kv[i] + "}", v);
        }
        return sb.ToString();
    }

    /// <summary>服务端字段的双语标签（label / label_en、name / name_en）</summary>
    public static string Bi(JObj j, string zhKey = "label", string enKey = "label_en")
    {
        if (IsZh) return j.Str(zhKey).Length > 0 ? j.Str(zhKey) : j.Str(enKey);
        return j.Str(enKey).Length > 0 ? j.Str(enKey) : j.Str(zhKey);
    }
}
