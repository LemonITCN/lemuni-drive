using System.Globalization;
using System.Text;
using System.Text.RegularExpressions;

namespace LemuniDrive;

// 「打开分享链接」对话框里与 WPF 无关的逻辑（docs/spec.md §8.4）：勾选树（逐级加载、分页、三态勾选、算出要转存的条目）、
// 错误码到对话框状态的对应、提取码的就地识别（只用于显示）、目标位置。单元测试见 Tests/Program.cs ShareTests。

/// <summary>分享里的一个条目（目录树的一个节点）。根节点是分享内的起始目录（通常是 /）。</summary>
internal sealed class ShareNode
{
    public string Path = "/";
    public string Name = "";
    public bool IsDir;
    /// <summary>大小；目录未知时为 -1</summary>
    public long Size = -1;
    public object? ModTime;
    public JObj Raw = new();
    public ShareNode? Parent;
    public readonly List<ShareNode> Children = new();
    public int Depth;
    /// <summary>已经取过第一页</summary>
    public bool Loaded;
    /// <summary>还有下一页时的续读游标</summary>
    public string NextCursor = "";
    public bool Expanded;
    public bool Loading;
    public string? Error;
    /// <summary>勾选：true 全选、false 未选、null 部分选中</summary>
    public bool? Checked = false;
    /// <summary>还没加载的后续页算不算选中（目录整体勾选后又取消了其中一项时为 true）</summary>
    public bool RestChecked;

    public bool HasMore => NextCursor.Length > 0;
}

/// <summary>当前勾选的汇总</summary>
internal sealed class ShareSelection
{
    /// <summary>根目录整体选中（转存时用 all: true）</summary>
    public bool All;
    /// <summary>要转存的分享内路径（目录整体转存，不再列出它下面的条目）</summary>
    public readonly List<string> Paths = new();
    public int Files;
    public int Dirs;
    public long Size;
    /// <summary>大小是否准确（选中了大小未知的目录时为 false，Size 只是已知部分）</summary>
    public bool SizeExact = true;
    /// <summary>部分选中、但后续页还没加载的目录：转存前要先把它们剩下的页取完</summary>
    public readonly List<ShareNode> NeedsRest = new();

    public int Count => All ? Files + Dirs : Paths.Count;
    public bool Empty => !All && Paths.Count == 0;
}

/// <summary>带三态勾选的分享目录树</summary>
internal sealed class ShareTree
{
    public readonly ShareNode Root;
    /// <summary>分享信息里的文件数与总大小（-1 为未知），根目录整体选中时用它</summary>
    public long InfoFiles = -1, InfoSize = -1;

    public ShareTree(string rootPath)
    {
        Root = new ShareNode { Path = rootPath.Length == 0 ? "/" : rootPath, Name = "", IsDir = true, Expanded = true, Depth = -1 };
    }

    /// <summary>按分享内路径找已加载的节点</summary>
    public ShareNode? Find(string path)
    {
        if (path == Root.Path) return Root;
        foreach (var n in All())
            if (n.Path == path) return n;
        return null;
    }

    /// <summary>全部已加载的节点（深度优先，不含根）</summary>
    public IEnumerable<ShareNode> All()
    {
        var stack = new Stack<ShareNode>();
        for (var i = Root.Children.Count - 1; i >= 0; i--) stack.Push(Root.Children[i]);
        while (stack.Count > 0)
        {
            var n = stack.Pop();
            yield return n;
            for (var i = n.Children.Count - 1; i >= 0; i--) stack.Push(n.Children[i]);
        }
    }

    /// <summary>界面要显示的行：展开了的目录的子项依次跟在后面</summary>
    public IEnumerable<ShareNode> Visible()
    {
        var stack = new Stack<ShareNode>();
        for (var i = Root.Children.Count - 1; i >= 0; i--) stack.Push(Root.Children[i]);
        while (stack.Count > 0)
        {
            var n = stack.Pop();
            yield return n;
            if (n.IsDir && n.Expanded)
                for (var i = n.Children.Count - 1; i >= 0; i--) stack.Push(n.Children[i]);
        }
    }

    /// <summary>
    /// 接上一页列表（/shares/inspect 的 entries，depth 为 1）：条目挂到 dir 下（路径的父目录不是 dir 时挂到已加载的父目录上），
    /// 同一路径不重复添加；新条目的勾选随父目录（父目录全选为选中，部分选中时按 RestChecked）。
    /// </summary>
    public void AddPage(ShareNode dir, IEnumerable<JObj> entries, string nextCursor)
    {
        var known = new HashSet<string>(All().Select(n => n.Path), StringComparer.Ordinal);
        foreach (var e in entries)
        {
            var path = e.Str("path");
            if (path.Length == 0 || known.Contains(path) || path == Root.Path) continue;
            var parent = dir;
            var pp = UPath.Parent(path);
            if (pp != dir.Path) parent = Find(pp) ?? dir;
            var inherit = parent.Checked == true || (parent.Checked == null && parent.RestChecked);
            var n = new ShareNode
            {
                Path = path,
                Name = ShareText.Clean(e.Str("name", UPath.Base(path))),
                IsDir = e.Bool("is_dir"),
                Size = e.Long("size", -1),
                ModTime = e["mod_time"],
                Raw = e,
                Parent = parent,
                Depth = parent.Depth + 1,
                Checked = inherit,
            };
            if (n.IsDir && n.Checked == true) n.RestChecked = true;
            parent.Children.Add(n);
            known.Add(path);
        }
        dir.Loaded = true;
        dir.NextCursor = nextCursor;
        Recompute(dir);
    }

    /// <summary>勾选或取消一个节点（连同它下面已加载的全部节点），再重算上级的三态</summary>
    public void SetChecked(ShareNode n, bool value)
    {
        SetSubtree(n, value);
        if (n.Parent != null) Recompute(n.Parent);
    }

    /// <summary>全选 / 全不选</summary>
    public void SetAll(bool value) => SetSubtree(Root, value);

    private static void SetSubtree(ShareNode n, bool value)
    {
        n.Checked = value;
        n.RestChecked = value;
        foreach (var c in n.Children) SetSubtree(c, value);
    }

    /// <summary>从 n 往上重算三态（目录的状态由已加载的子项与「后续页」决定）</summary>
    private void Recompute(ShareNode n)
    {
        for (var cur = n; cur != null; cur = cur.Parent)
        {
            if (!cur.Loaded || cur.Children.Count == 0 && !cur.HasMore)
            {
                // 没加载过的目录、空目录：保持自己的勾选
                if (cur.Checked == null) cur.Checked = cur.RestChecked;
                continue;
            }
            var anyOn = cur.Children.Any(c => c.Checked != false) || (cur.HasMore && cur.RestChecked);
            var allOn = cur.Children.All(c => c.Checked == true) && (!cur.HasMore || cur.RestChecked);
            var was = cur.Checked;
            cur.Checked = allOn ? true : anyOn ? null : false;
            // 由全选变成部分选中：没加载的后续页仍算选中（用户只取消了看得见的某几项）
            if (was == true && cur.Checked == null) cur.RestChecked = true;
            if (cur.Checked == false) cur.RestChecked = false;
            if (cur.Checked == true) cur.RestChecked = true;
        }
    }

    /// <summary>汇总当前勾选</summary>
    public ShareSelection Selection()
    {
        var s = new ShareSelection();
        if (Root.Checked == true)
        {
            s.All = true;
            if (InfoFiles >= 0 && InfoSize >= 0)
            {
                s.Files = (int)Math.Min(int.MaxValue, InfoFiles);
                s.Size = InfoSize;
                s.Dirs = 0;
                return s;
            }
            foreach (var c in Root.Children) Count(c, s);
            if (Root.HasMore) s.SizeExact = false;
            return s;
        }
        Walk(Root, s);
        return s;
    }

    private static void Walk(ShareNode dir, ShareSelection s)
    {
        foreach (var c in dir.Children)
        {
            if (c.Checked == true)
            {
                s.Paths.Add(c.Path);
                Count(c, s);
            }
            else if (c.Checked == null) Walk(c, s);
        }
        if (dir.Checked == null && dir.HasMore && dir.RestChecked) s.NeedsRest.Add(dir);
    }

    private static void Count(ShareNode n, ShareSelection s)
    {
        if (!n.IsDir)
        {
            s.Files++;
            if (n.Size >= 0) s.Size += n.Size;
            else s.SizeExact = false;
            return;
        }
        s.Dirs++;
        if (n.Size >= 0)
        {
            s.Size += n.Size;
            return;
        }
        // 目录大小未知：已加载完的目录按子项累计，否则只算已知部分
        if (!n.Loaded || n.HasMore) s.SizeExact = false;
        foreach (var c in n.Children)
        {
            if (c.IsDir) CountInside(c, s);
            else if (c.Size >= 0) s.Size += c.Size;
            else s.SizeExact = false;
        }
    }

    private static void CountInside(ShareNode d, ShareSelection s)
    {
        if (d.Size >= 0)
        {
            s.Size += d.Size;
            return;
        }
        if (!d.Loaded || d.HasMore) s.SizeExact = false;
        foreach (var c in d.Children)
        {
            if (c.IsDir) CountInside(c, s);
            else if (c.Size >= 0) s.Size += c.Size;
            else s.SizeExact = false;
        }
    }
}

/// <summary>对话框的状态（错误都在对话框内显示，不弹二级对话框）</summary>
internal enum ShareState
{
    /// <summary>还没输入链接</summary>
    Idle,
    /// <summary>文本里没有认出分享链接</summary>
    NoLink,
    /// <summary>认出了网盘但暂不支持</summary>
    Unsupported,
    Loading,
    /// <summary>已打开，显示目录树</summary>
    Ready,
    NeedPassword,
    WrongPassword,
    Unavailable,
    Verification,
    /// <summary>没有能打开这个分享的同网盘登录存储（也不能匿名打开）</summary>
    NoStorage,
    RateLimited,
    /// <summary>用来打开分享的存储登录失效</summary>
    AuthExpired,
    /// <summary>后台服务太旧，没有 /shares 接口</summary>
    OldDaemon,
    Failed,
}

internal static class ShareText
{
    private static readonly Regex UrlRe = new(@"(?:https?://)?(?:[a-z0-9-]+\.)+[a-z]{2,}(?:/[^\s""'<>，。；、）)】]*)?", RegexOptions.IgnoreCase | RegexOptions.CultureInvariant);
    private static readonly Regex NearRe = new(@"(?:提取码|访问码|密码|提取|code|pwd)\s*[:：=]?\s*([A-Za-z0-9]{4,8})(?![A-Za-z0-9])", RegexOptions.IgnoreCase | RegexOptions.CultureInvariant);
    private static readonly string[] UrlKeys = { "pwd", "password", "passcode", "pass", "code" };

    /// <summary>
    /// 从文本里找第 index 个链接附近的提取码（只用于在对话框里显示；真正的识别在内核，§8.4「识别」）：
    /// 地址参数 pwd / password / passcode 优先，否则取地址后 60 个字符内「提取码 / 访问码 / 密码 / 提取 / code / pwd」后的 4–8 位字母数字。
    /// url 为 parse 返回的规范化地址（用来定位是文本里的哪个链接），为空时取第一个地址。
    /// </summary>
    public static string ExtractPassword(string text, string? url = null)
    {
        if (string.IsNullOrEmpty(text)) return "";
        var matches = UrlRe.Matches(text).Cast<Match>().Where(m => m.Value.Contains('/')).ToList();
        Match? hit = null;
        if (!string.IsNullOrEmpty(url))
        {
            var key = StripScheme(url!).Split('?')[0].TrimEnd('/');
            hit = matches.FirstOrDefault(m => StripScheme(m.Value).Split('?')[0].TrimEnd('/').Equals(key, StringComparison.OrdinalIgnoreCase));
        }
        hit ??= matches.FirstOrDefault();
        if (hit == null)
        {
            var only = NearRe.Match(text);
            return only.Success ? only.Groups[1].Value : "";
        }
        var q = hit.Value.IndexOf('?');
        if (q >= 0)
        {
            foreach (var part in hit.Value.Substring(q + 1).Split('&', '#'))
            {
                var eq = part.IndexOf('=');
                if (eq <= 0) continue;
                var k = part.Substring(0, eq);
                var v = Uri.UnescapeDataString(part.Substring(eq + 1));
                if (UrlKeys.Contains(k, StringComparer.OrdinalIgnoreCase) && Regex.IsMatch(v, "^[A-Za-z0-9]{4,8}$")) return v;
            }
        }
        var after = text.Substring(hit.Index + hit.Length);
        if (after.Length > 60) after = after.Substring(0, 60);
        var m2 = NearRe.Match(after);
        return m2.Success ? m2.Groups[1].Value : "";
    }

    private static string StripScheme(string u)
    {
        var i = u.IndexOf("://", StringComparison.Ordinal);
        return i >= 0 ? u.Substring(i + 3) : u;
    }

    /// <summary>分享里的文件名、标题是外部数据：去掉控制字符（含双向文字控制符）</summary>
    public static string Clean(string s)
    {
        if (string.IsNullOrEmpty(s)) return "";
        var sb = new StringBuilder(s.Length);
        foreach (var c in s)
        {
            if (char.IsControl(c)) continue;
            if (c is >= '‪' and <= '‮' or >= '⁦' and <= '⁩' or '‎' or '‏') continue;
            sb.Append(c);
        }
        return sb.ToString().Trim();
    }

    /// <summary>链接的简短显示：去掉协议，过长时中间省略</summary>
    public static string ShortUrl(string url, int max = 48)
    {
        var s = StripScheme(url);
        return s.Length <= max ? s : s.Substring(0, max - 12) + "…" + s.Substring(s.Length - 11);
    }

    /// <summary>
    /// 接口错误码 → 对话框状态。passwordGiven：这次请求带了（用户输入的或文本里识别出的）提取码，
    /// 此时 share_password_required 视为提取码错误。status 是 HTTP 状态码（404 且没有错误码时是后台服务太旧）。
    /// </summary>
    public static ShareState StateFor(string code, bool passwordGiven, int status = 0) => code switch
    {
        "share_password_required" => passwordGiven ? ShareState.WrongPassword : ShareState.NeedPassword,
        "share_unavailable" => ShareState.Unavailable,
        "verification_required" => ShareState.Verification,
        "not_supported" => ShareState.NoStorage,
        "rate_limited" => ShareState.RateLimited,
        "auth_expired" or "reauth_required" => ShareState.AuthExpired,
        "" when status == 404 => ShareState.OldDaemon,
        "not_found" when status == 404 => ShareState.OldDaemon,
        "unknown_endpoint" or "no_route" => ShareState.OldDaemon,
        _ => ShareState.Failed,
    };

    /// <summary>统一路径的第一段（存储名）；根目录为空</summary>
    public static string StorageOf(string path) => UPath.Segments(path).FirstOrDefault() ?? "";

    /// <summary>
    /// 默认目标位置：同网盘第一个可写存储（can_save_to[0]）的上次转存目录（lastDir 返回存储内路径，如 /来自分享；没有记过为空）。
    /// 没有可写存储时为空。
    /// </summary>
    public static string DefaultTarget(IList<string> canSaveTo, Func<string, string> lastDir)
    {
        if (canSaveTo.Count == 0) return "";
        var st = canSaveTo[0];
        var d = lastDir(st);
        if (string.IsNullOrEmpty(d) || d == "/") return "/" + st;
        return "/" + st + (d.StartsWith("/", StringComparison.Ordinal) ? d : "/" + d);
    }

    /// <summary>目标路径在存储内的部分（记作上次转存目录）：/百度/来自分享 → /来自分享</summary>
    public static string InsideStorage(string target)
    {
        var segs = UPath.Segments(target);
        return segs.Count <= 1 ? "/" : "/" + string.Join("/", segs.Skip(1));
    }

    /// <summary>
    /// 是否跨网盘：目标存储的驱动与分享的网盘不同（targetDriver 为空表示不知道，例如远程服务器上的存储，按跨网盘处理，
    /// 除非目标存储就在 can_save_to 里）。
    /// </summary>
    public static bool IsCross(string target, string provider, string targetDriver, IList<string> canSaveTo)
    {
        var st = StorageOf(target);
        if (st.Length == 0) return false;
        if (canSaveTo.Contains(st)) return false;
        return targetDriver != provider;
    }
}
