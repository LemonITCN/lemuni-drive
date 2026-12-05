using System.Globalization;

namespace LemuniDrive;

/// <summary>
/// 一个目录的显示方式（docs/design.md §3）：视图（cards 卡片 / list 列表）、排序列与方向、卡片大小。
/// 按「存储 + 目录」（即统一路径）记在界面偏好里；没有记过的目录用外观设置里的默认值。
/// </summary>
internal sealed class ViewState
{
    public string View = "cards";
    public string Sort = "name";
    public bool Desc;
    public double Size = Browse.DefaultCard;

    public ViewState Clone() => new() { View = View, Sort = Sort, Desc = Desc, Size = Size };

    public JObj ToJson() => Json.O("view", View, "sort", Sort, "desc", Desc, "size", Size);

    public static ViewState FromJson(JObj? o, ViewState fallback)
    {
        if (o == null) return fallback.Clone();
        var v = o.Str("view");
        return new ViewState
        {
            View = v is "cards" or "list" ? v : fallback.View,
            Sort = Browse.SortKeys.Contains(o.Str("sort")) ? o.Str("sort") : fallback.Sort,
            Desc = o.Bool("desc", fallback.Desc),
            Size = Browse.ClampCard(o.Num("size", fallback.Size)),
        };
    }

    public bool SameAs(ViewState o) => View == o.View && Sort == o.Sort && Desc == o.Desc && Math.Abs(Size - o.Size) < 0.5;
}

/// <summary>卡片网格的排布结果</summary>
internal readonly struct CardLayout
{
    public readonly int Columns;
    public readonly double CardWidth, CardHeight, ThumbHeight, Gap, Pad;
    public readonly int Rows;
    public readonly double TotalHeight;

    public CardLayout(int columns, double cardWidth, double thumbHeight, double metaHeight, double gap, double pad, int count)
    {
        Columns = columns;
        CardWidth = cardWidth;
        ThumbHeight = thumbHeight;
        CardHeight = thumbHeight + metaHeight;
        Gap = gap;
        Pad = pad;
        Rows = count == 0 ? 0 : (count + columns - 1) / columns;
        TotalHeight = Rows == 0 ? 0 : pad * 2 + Rows * CardHeight + (Rows - 1) * gap;
    }

    public double X(int index) => Pad + index % Columns * (CardWidth + Gap);
    public double Y(int index) => Pad + index / Columns * (CardHeight + Gap);

    /// <summary>与区间 [top, bottom) 相交的行（含）</summary>
    public (int First, int Last) RowsIn(double top, double bottom)
    {
        if (Rows == 0) return (0, -1);
        var step = CardHeight + Gap;
        var first = (int)Math.Floor((top - Pad) / step);
        var last = (int)Math.Floor((bottom - Pad) / step);
        return (Math.Max(0, first), Math.Min(Rows - 1, last));
    }

    /// <summary>某点上的条目序号（落在卡片之间的空隙里为 -1）</summary>
    public int HitTest(double x, double y, int count)
    {
        if (Rows == 0 || x < Pad || y < Pad) return -1;
        var col = (int)Math.Floor((x - Pad) / (CardWidth + Gap));
        var row = (int)Math.Floor((y - Pad) / (CardHeight + Gap));
        if (col >= Columns || row >= Rows) return -1;
        if (x - Pad - col * (CardWidth + Gap) > CardWidth || y - Pad - row * (CardHeight + Gap) > CardHeight) return -1;
        var i = row * Columns + col;
        return i < count ? i : -1;
    }
}

/// <summary>
/// 文件浏览的纯逻辑（与 WPF 无关，单元测试覆盖）：排序、隐藏文件与扩展名、卡片排布、文件类型与颜色、存储图标缩写、
/// 账号型存储、标签标题、重名时的新名字、强调色调色板（docs/design.md §1、§3、§5、§8）。
/// </summary>
internal static class Browse
{
    public const double MinCard = 96, MaxCard = 240, DefaultCard = 150;
    public static readonly string[] SortKeys = { "name", "modified", "size", "kind", "region", "created", "storage_class", "path" };

    public static double ClampCard(double v) => double.IsNaN(v) ? DefaultCard : Math.Max(MinCard, Math.Min(MaxCard, Math.Round(v)));

    /// <summary>统一路径的第一段（存储名，或远程服务器名）；根目录为空串</summary>
    public static string StorageOf(string path)
    {
        var t = path.Trim('/');
        var i = t.IndexOf('/');
        return i < 0 ? t : t.Substring(0, i);
    }

    public static string StorageRoot(string path) => StorageOf(path) is { Length: > 0 } s ? "/" + s : "/";

    public static int Depth(string path) => path.Split(new[] { '/' }, StringSplitOptions.RemoveEmptyEntries).Length;

    /// <summary>账号型存储（spec §6、docs/design.md §8）：根目录第一层是存储桶</summary>
    public static bool IsAccountDriver(string driver) => driver is "cos_account" or "oss_account" or "s3_account" || driver.EndsWith("_account", StringComparison.Ordinal);

    // ---------- 排序 ----------

    /// <summary>
    /// 像资源管理器一样「自然排序」：数字串按数值比较（file2 在 file10 前面），其余不区分大小写。
    /// </summary>
    public static int NaturalCompare(string a, string b)
    {
        int i = 0, j = 0;
        while (i < a.Length && j < b.Length)
        {
            if (char.IsDigit(a[i]) && char.IsDigit(b[j]))
            {
                var si = i;
                var sj = j;
                while (si < a.Length && a[si] == '0') si++;
                while (sj < b.Length && b[sj] == '0') sj++;
                var ei = si;
                var ej = sj;
                while (ei < a.Length && char.IsDigit(a[ei])) ei++;
                while (ej < b.Length && char.IsDigit(b[ej])) ej++;
                var li = ei - si;
                var lj = ej - sj;
                if (li != lj) return li < lj ? -1 : 1;
                var c = string.CompareOrdinal(a, si, b, sj, li);
                if (c != 0) return c < 0 ? -1 : 1;
                i = ei;
                j = ej;
                continue;
            }
            var x = char.ToLowerInvariant(a[i]);
            var y = char.ToLowerInvariant(b[j]);
            if (x != y)
            {
                var c = string.Compare(x.ToString(), y.ToString(), CultureInfo.InvariantCulture, CompareOptions.IgnoreCase);
                if (c != 0) return c;
                return x < y ? -1 : 1;
            }
            i++;
            j++;
        }
        return (a.Length - i).CompareTo(b.Length - j);
    }

    public static readonly IComparer<string> Natural = Comparer<string>.Create(NaturalCompare);

    private static DateTime TimeOf(object? v)
    {
        if (v is string s && DateTimeOffset.TryParse(s, CultureInfo.InvariantCulture, DateTimeStyles.AssumeUniversal, out var d) && d.Year > 1) return d.UtcDateTime;
        return DateTime.MinValue;
    }

    /// <summary>
    /// 排序：目录（存储、远程服务器、存储桶）始终在前，组内按 key 排，key 相同时按名字自然排序。
    /// key：name / modified / size / kind / region / created / storage_class / path。
    /// </summary>
    public static List<JObj> Sort(IEnumerable<JObj> items, string key, bool desc)
    {
        int Cmp(JObj a, JObj b)
        {
            var da = a.Bool("is_dir") || a.Str("kind").Length > 0;
            var db = b.Bool("is_dir") || b.Str("kind").Length > 0;
            if (da != db) return da ? -1 : 1;
            var c = key switch
            {
                "modified" => TimeOf(a["mod_time"]).CompareTo(TimeOf(b["mod_time"])),
                "size" => a.Long("size").CompareTo(b.Long("size")),
                "kind" => string.CompareOrdinal(KindSortKey(a), KindSortKey(b)),
                "region" => NaturalCompare(Extra(a, "region"), Extra(b, "region")),
                "storage_class" => NaturalCompare(Extra(a, "storage_class"), Extra(b, "storage_class")),
                "created" => TimeOf(a.ObjOrEmpty("extra")["created"]).CompareTo(TimeOf(b.ObjOrEmpty("extra")["created"])),
                "path" => NaturalCompare(a.Str("path"), b.Str("path")),
                _ => 0,
            };
            if (c == 0) c = NaturalCompare(a.Str("name"), b.Str("name"));
            return desc ? -c : c;
        }
        var list = items.ToList();
        // List.Sort 不稳定：带上原序号保证相同键时次序不变
        var idx = list.Select((x, i) => (x, i)).ToList();
        idx.Sort((p, q) =>
        {
            var c = Cmp(p.x, q.x);
            return c != 0 ? c : p.i.CompareTo(q.i);
        });
        return idx.Select(p => p.x).ToList();
    }

    public static string Extra(JObj e, string k) => Json.AsString(e.ObjOrEmpty("extra")[k], "");

    private static string KindSortKey(JObj e) => e.Bool("is_dir") ? "" : Ext(e.Str("name"));

    // ---------- 隐藏文件与扩展名 ----------

    /// <summary>以点开头的名字视为隐藏文件（与各端一致）</summary>
    public static bool IsHidden(JObj e) => e.Str("kind").Length == 0 && e.Str("name").StartsWith(".", StringComparison.Ordinal);

    public static List<JObj> Filter(IEnumerable<JObj> items, bool showHidden) => showHidden ? items.ToList() : items.Where(e => !IsHidden(e)).ToList();

    /// <summary>扩展名（小写，不带点）；以点开头且没有第二个点的名字（.gitignore）没有扩展名</summary>
    public static string Ext(string name)
    {
        var i = name.LastIndexOf('.');
        return i <= 0 || i == name.Length - 1 ? "" : name.Substring(i + 1).ToLowerInvariant();
    }

    /// <summary>界面上显示的名字：不显示扩展名时去掉文件的扩展名（目录不动）</summary>
    public static string DisplayName(string name, bool isDir, bool showExt)
    {
        if (showExt || isDir) return name;
        var i = name.LastIndexOf('.');
        return i <= 0 ? name : name.Substring(0, i);
    }

    // ---------- 卡片排布 ----------

    /// <summary>
    /// 卡片网格（docs/design.md §3）：最小宽度 size（96–240），列数按可用宽度取最多，卡片再拉伸占满一行；
    /// 缩略图 4:3，下方名字与次要信息占 metaHeight。
    /// </summary>
    public static CardLayout Layout(double width, double size, int count, double metaHeight, double gap = 12, double pad = 14)
    {
        size = ClampCard(size);
        if (double.IsNaN(width) || double.IsInfinity(width) || width <= 0) width = size + pad * 2;
        var inner = Math.Max(size, width - pad * 2);
        var cols = Math.Max(1, (int)Math.Floor((inner + gap) / (size + gap)));
        var cw = Math.Floor((inner - (cols - 1) * gap) / cols);
        var thumb = Math.Round(cw * 3 / 4);
        return new CardLayout(cols, cw, thumb, metaHeight, gap, pad, count);
    }

    // ---------- 文件类型与颜色 ----------

    private static readonly Dictionary<string, string> KindByExt = BuildKinds();

    private static Dictionary<string, string> BuildKinds()
    {
        var m = new Dictionary<string, string>(StringComparer.Ordinal);
        void Add(string kind, string exts)
        {
            foreach (var e in exts.Split(' ')) m[e] = kind;
        }
        Add("image", "png jpg jpeg gif bmp webp heic heif svg tif tiff ico avif raw cr2 nef");
        Add("video", "mp4 mov mkv avi wmv webm m4v flv ts m2ts 3gp");
        Add("audio", "mp3 wav flac aac m4a ogg opus wma ape");
        Add("pdf", "pdf");
        Add("doc", "doc docx rtf odt pages wps epub mobi azw3");
        Add("sheet", "xls xlsx csv ods numbers tsv");
        Add("slide", "ppt pptx odp key");
        Add("archive", "zip 7z rar tar gz tgz bz2 xz zst iso dmg cab");
        Add("code", "go cs js ts tsx jsx py rs swift java kt c cc cpp h hpp sh ps1 bat json yaml yml toml xml html css scss sql vue php rb lua dart");
        Add("text", "txt md log ini conf cfg env");
        Add("exe", "exe msi apk ipa app deb rpm appimage");
        return m;
    }

    /// <summary>文件类型：folder / image / video / audio / pdf / doc / sheet / slide / archive / code / text / exe / file</summary>
    public static string FileKind(string name, bool isDir)
    {
        if (isDir) return "folder";
        return KindByExt.TryGetValue(Ext(name), out var k) ? k : "file";
    }

    /// <summary>文件标签的颜色（docs/design.md §3：PDF 红、文档蓝、表格绿、压缩包琥珀、代码灰紫……），深色下略提亮</summary>
    public static string KindColor(string kind, bool dark) => kind switch
    {
        "pdf" => dark ? "#E0675C" : "#D9493D",
        "doc" => dark ? "#5B8FF0" : "#2F6FE4",
        "sheet" => dark ? "#3FB56B" : "#1E8A4C",
        "slide" => dark ? "#EE8A4A" : "#D9661F",
        "archive" => dark ? "#D9A23A" : "#C08414",
        "code" => dark ? "#9488C9" : "#6E6496",
        "image" => dark ? "#3FAFA0" : "#1F8F80",
        "video" => dark ? "#C46BD6" : "#9B45B0",
        "audio" => dark ? "#E0679A" : "#C2457A",
        "exe" => dark ? "#7C8B83" : "#56645C",
        "text" => dark ? "#8C978F" : "#6B7A70",
        _ => dark ? "#7A857D" : "#8B968E",
    };

    /// <summary>文件标签上的文字：扩展名大写，最多 4 个字符；没有扩展名时为空</summary>
    public static string TagText(string name)
    {
        var e = Ext(name).ToUpperInvariant();
        return e.Length > 4 ? e.Substring(0, 4) : e;
    }

    // ---------- 存储的品牌色方块 ----------

    /// <summary>
    /// 侧栏存储卡片左侧的品牌色方块（docs/design.md §2）：两字以内的缩写与底色。按驱动给（网盘取中文名首字，协议类给缩写），
    /// 没有登记的驱动取存储名首字。
    /// </summary>
    public static (string Abbr, string Color) Brand(string driver, string name, bool zh)
    {
        var (z, e, c) = driver switch
        {
            "baidu" => ("百", "BD", "#2F6FE4"),
            "aliyundrive" => ("阿", "AL", "#5B5BD6"),
            "cos" or "cos_account" => ("腾", "TC", "#1F8FE0"),
            "oss" or "oss_account" => ("阿", "AY", "#E8711C"),
            "s3" or "s3_account" => ("S3", "S3", "#E07B1F"),
            "webdav" => ("DAV", "DAV", "#3E8E7E"),
            "sftp" => ("SF", "SF", "#55606A"),
            "ftp" => ("FTP", "FTP", "#6B6F86"),
            "smb" => ("SMB", "SMB", "#4D6FA8"),
            "onedrive" => ("OD", "OD", "#0F6CBD"),
            "googledrive" => ("G", "G", "#1A73E8"),
            "dropbox" => ("DB", "DB", "#0061FE"),
            "azureblob" => ("AZ", "AZ", "#0A7CC1"),
            "local" => (zh ? "本" : "PC", "PC", "#5C685F"),
            "lemuni" => ("L", "L", "#2F9E57"),
            "pan123" => ("123", "123", "#3C7BF4"),
            "cloud115" => ("115", "115", "#2777F8"),
            "quark" => ("夸", "QK", "#4A6CF7"),
            "tianyi" => ("天", "TY", "#1E8BF0"),
            "uc" => ("UC", "UC", "#F08A24"),
            _ => ("", "", "#5C685F"),
        };
        var abbr = zh ? z : e;
        if (abbr.Length == 0)
        {
            var t = name.Trim();
            abbr = t.Length == 0 ? "?" : char.IsSurrogate(t[0]) && t.Length > 1 ? t.Substring(0, 2) : t.Substring(0, 1).ToUpperInvariant();
        }
        if (abbr.Length > 3) abbr = abbr.Substring(0, 3);
        return (abbr, c);
    }

    // ---------- 标签页 ----------

    /// <summary>标签标题（docs/design.md §4）：「存储名 · 当前目录名」；在存储根目录时只有存储名；根目录为 rootName</summary>
    public static string TabTitle(string path, string rootName)
    {
        var segs = path.Split(new[] { '/' }, StringSplitOptions.RemoveEmptyEntries);
        if (segs.Length == 0) return rootName;
        if (segs.Length == 1) return segs[0];
        return segs[0] + " · " + segs[segs.Length - 1];
    }

    // ---------- 重名 ----------

    /// <summary>「保留两者」时的新名字：a.txt → a (2).txt，已有 (2) 时继续往后数</summary>
    public static string UniqueName(string name, ICollection<string> existing)
    {
        if (!existing.Contains(name)) return name;
        var i = name.LastIndexOf('.');
        var stem = i > 0 ? name.Substring(0, i) : name;
        var ext = i > 0 ? name.Substring(i) : "";
        for (var n = 2; n < 10000; n++)
        {
            var c = $"{stem} ({n}){ext}";
            if (!existing.Contains(c)) return c;
        }
        return stem + " (" + Guid.NewGuid().ToString("N").Substring(0, 6) + ")" + ext;
    }

    /// <summary>目标目录是不是源条目自己或它的子目录（复制 / 移动到自身里面不允许）</summary>
    public static bool IsInside(string dir, string src) => dir == src || dir.StartsWith(src.TrimEnd('/') + "/", StringComparison.Ordinal);

    // ---------- 强调色（docs/design.md §5） ----------

    public static readonly string[] AccentIds = { "green", "blue", "indigo", "coral", "graphite" };

    /// <summary>强调色三件套（accent、accent-soft、accent-ink），浅色 / 深色各一套；读不到的 id 用柠檬绿</summary>
    public static (string Accent, string Soft, string Ink) AccentPalette(string id, bool dark) => (id, dark) switch
    {
        ("blue", false) => ("#2F6FE4", "#E3ECFC", "#1D4FB3"),
        ("blue", true) => ("#5E97F6", "#1A2A45", "#A3C3FF"),
        ("indigo", false) => ("#5B5BD6", "#ECECFB", "#3D3DA8"),
        ("indigo", true) => ("#8D8DF2", "#26264A", "#BCBCFF"),
        ("coral", false) => ("#D9622F", "#FBE9E1", "#A94416"),
        ("coral", true) => ("#F0875A", "#3D2319", "#FFB496"),
        ("graphite", false) => ("#4B5650", "#E7EBE8", "#2C3430"),
        ("graphite", true) => ("#AAB5AF", "#2A312D", "#D7DFDA"),
        (_, false) => ("#2F9E57", "#E3F3E8", "#1F7A40"),
        _ => ("#4CC277", "#1D3325", "#7FDCA0"),
    };
}
