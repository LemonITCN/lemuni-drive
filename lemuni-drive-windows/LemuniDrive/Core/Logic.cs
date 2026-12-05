using System.Globalization;
using System.Text;

namespace LemuniDrive;

/// <summary>给人看的大小、速度、时间（按界面语言，而不是系统语言）</summary>
internal static class Fmt
{
    public static CultureInfo Culture => L.IsZh ? CultureInfo.GetCultureInfo("zh-CN") : CultureInfo.GetCultureInfo("en-US");

    /// <summary>与资源管理器一致按 1024 进位、写 KB / MB</summary>
    public static string Bytes(long n)
    {
        if (n < 0) return "—";
        if (n < 1024) return n.ToString(CultureInfo.InvariantCulture) + " B";
        var units = new[] { "KB", "MB", "GB", "TB", "PB" };
        double v = n / 1024.0;
        var i = 0;
        while (v >= 1024 && i < units.Length - 1)
        {
            v /= 1024;
            i++;
        }
        var s = v >= 100 ? v.ToString("0", CultureInfo.InvariantCulture) : v >= 10 ? v.ToString("0.#", CultureInfo.InvariantCulture) : v.ToString("0.##", CultureInfo.InvariantCulture);
        return s + " " + units[i];
    }

    public static string Speed(double bps) => bps > 0 ? Bytes((long)bps) + "/s" : "";

    public static string Duration(double seconds)
    {
        if (double.IsNaN(seconds) || double.IsInfinity(seconds) || seconds <= 0) return "";
        var t = TimeSpan.FromSeconds(Math.Round(seconds));
        if (L.IsZh)
        {
            if (t.TotalHours >= 1) return $"{(int)t.TotalHours} 小时 {t.Minutes} 分";
            if (t.TotalMinutes >= 1) return $"{t.Minutes} 分 {t.Seconds} 秒";
            return $"{t.Seconds} 秒";
        }
        if (t.TotalHours >= 1) return $"{(int)t.TotalHours}h {t.Minutes}m";
        if (t.TotalMinutes >= 1) return $"{t.Minutes}m {t.Seconds}s";
        return $"{t.Seconds}s";
    }

    /// <summary>JSON 里的时间（RFC 3339 字符串或 Unix 秒）→ 本地时间；零值、空值为 null</summary>
    public static DateTime? Time(object? v)
    {
        switch (v)
        {
            case string s when s.Length > 0:
                if (DateTimeOffset.TryParse(s, CultureInfo.InvariantCulture, DateTimeStyles.AssumeUniversal, out var d))
                {
                    if (d.Year <= 1) return null;
                    return d.LocalDateTime;
                }
                return null;
            case double n when n > 0:
                return DateTimeOffset.FromUnixTimeMilliseconds((long)(n > 1e12 ? n : n * 1000)).LocalDateTime;
            default:
                return null;
        }
    }

    public static string Date(object? v) => Date(Time(v));

    public static string Date(DateTime? d)
    {
        if (d == null) return "—";
        var x = d.Value;
        var today = DateTime.Today;
        var time = x.ToString("HH:mm", CultureInfo.InvariantCulture);
        if (x.Date == today) return (L.IsZh ? "今天 " : "Today ") + time;
        if (x.Date == today.AddDays(-1)) return (L.IsZh ? "昨天 " : "Yesterday ") + time;
        return x.ToString(L.IsZh ? "yyyy/M/d HH:mm" : "MMM d, yyyy HH:mm", Culture);
    }

    public static string Rfc3339(DateTime t) => t.ToUniversalTime().ToString("yyyy-MM-dd'T'HH:mm:ss'Z'", CultureInfo.InvariantCulture);

    public static string N(long n) => n.ToString("N0", Culture);
}

/// <summary>统一路径工具（spec §7）：以 / 开头、/ 分隔</summary>
internal static class UPath
{
    public static string Join(string dir, string name) => dir == "/" ? "/" + name : dir.TrimEnd('/') + "/" + name;

    public static string Parent(string p)
    {
        if (p == "/" || p.Length == 0) return "/";
        var t = p.TrimEnd('/');
        var i = t.LastIndexOf('/');
        return i <= 0 ? "/" : t.Substring(0, i);
    }

    public static string Base(string p)
    {
        var t = p.TrimEnd('/');
        var i = t.LastIndexOf('/');
        return i < 0 ? t : t.Substring(i + 1);
    }

    public static List<string> Segments(string p) => p.Split(new[] { '/' }, StringSplitOptions.RemoveEmptyEntries).ToList();

    /// <summary>名字里不能有 / 与 \、不能是 . 或 ..</summary>
    public static bool ValidName(string n) => n.Trim().Length > 0 && n.IndexOfAny(new[] { '/', '\\' }) < 0 && n != "." && n != "..";
}

/// <summary>
/// 驱动配置表单（vfs.DriverInfo.Fields）的纯逻辑：显示条件、初始值、校验、提交内容。与 Web 的 lib/driverForm.ts、
/// macOS 的 DriverForm.swift 同一套规则；界面不写死任何驱动的字段（spec §6）。
/// 密钥字段只写不读（spec §12.3）：接口返回 {"set": true} 表示已设置；修改时留空表示保持原值；修改了标记 endpoint 的字段时，全部可见密钥字段必须重新输入。
/// </summary>
internal static class DriverForm
{
    public static bool IsSecretSet(object? v) => v is JObj o && o.Bool("set");

    /// <summary>字段默认值：bool 为 false，select 为第一项，其余为空串</summary>
    public static object? DefaultOf(JObj f)
    {
        if (f.Has("default") && f["default"] != null) return f["default"];
        if (f.Str("type") == "bool") return false;
        if (f.Str("type") == "select" && f.ArrOrEmpty("options").Objs().FirstOrDefault() is { } first) return first["value"];
        return "";
    }

    private static string S(object? v) => v == null ? "" : Json.AsString(v);
    private static bool Same(object? a, object? b) => S(a) == S(b);

    /// <summary>按 show_if 判断是否显示；条件值可以是数组（任一相等即可）</summary>
    public static bool Visible(JObj f, IDictionary<string, object?> values, IList<JObj> fields)
    {
        var cond = f.Obj("show_if");
        if (cond == null || cond.Count == 0) return true;
        foreach (var kv in cond)
        {
            var dep = fields.FirstOrDefault(x => x.Str("key") == kv.Key);
            var have = values.TryGetValue(kv.Key, out var hv) ? hv : dep != null ? DefaultOf(dep) : null;
            if (kv.Value is JArr arr)
            {
                if (!arr.Any(w => Same(w, have))) return false;
            }
            else if (!Same(kv.Value, have)) return false;
        }
        return true;
    }

    public static List<JObj> VisibleFields(IList<JObj> fields, IDictionary<string, object?> values) => fields.Where(f => Visible(f, values, fields)).ToList();

    /// <summary>初始值：编辑时取已有配置（密钥字段一律留空），否则取默认值</summary>
    public static Dictionary<string, object?> InitialValues(IList<JObj> fields, JObj? config = null)
    {
        var o = new Dictionary<string, object?>(StringComparer.Ordinal);
        foreach (var f in fields)
        {
            var k = f.Str("key");
            if (f.Bool("secret")) o[k] = "";
            else if (config != null && config.Has(k) && !IsSecretSet(config[k])) o[k] = config[k];
            else o[k] = DefaultOf(f);
        }
        return o;
    }

    private static bool IsEmpty(object? v) => v == null || v is string s && s.Trim().Length == 0;

    /// <summary>按字段类型转换输入值；数字非法时第二项为 false</summary>
    private static (object? Value, bool Ok) Coerce(JObj f, object? v)
    {
        var t = f.Str("type");
        if (t == "bool") return (Json.AsBool(v), true);
        if (t == "number")
        {
            if (IsEmpty(v)) return (null, true);
            if (v is double) return (v, true);
            if (double.TryParse(S(v).Trim(), NumberStyles.Float, CultureInfo.InvariantCulture, out var d) && !double.IsNaN(d) && !double.IsInfinity(d)) return (d, true);
            return (null, false);
        }
        if (f.Bool("secret") || t == "password" || t == "textarea") return (S(v), true);
        if (v is string s) return (s.Trim(), true);
        return (v, true);
    }

    public static bool EndpointChanged(IList<JObj> fields, IDictionary<string, object?> values, JObj? original)
    {
        if (original == null) return false;
        return fields.Any(f =>
        {
            if (!f.Bool("endpoint") || !Visible(f, values, fields)) return false;
            values.TryGetValue(f.Str("key"), out var raw);
            var (v, _) = Coerce(f, raw);
            var before = original.Has(f.Str("key")) ? original[f.Str("key")] : DefaultOf(f);
            return !Same(v, before);
        });
    }

    /// <summary>生成提交给接口的 config 与逐字段错误（required / number / reenter）。新建提交全部可见字段；修改只提交改过的非密钥字段与填写了的密钥字段。</summary>
    public static (JObj Config, Dictionary<string, string> Errors) Build(IList<JObj> fields, IDictionary<string, object?> values, bool edit, JObj? original = null, bool authorized = false)
    {
        var config = new JObj();
        var errors = new Dictionary<string, string>(StringComparer.Ordinal);
        var reenter = edit && EndpointChanged(fields, values, original);
        foreach (var f in VisibleFields(fields, values))
        {
            var k = f.Str("key");
            values.TryGetValue(k, out var raw);
            if (f.Bool("from_auth") && IsEmpty(raw)) continue;
            if (f.Bool("secret"))
            {
                var typed = !IsEmpty(raw);
                var wasSet = IsSecretSet(original?[k]);
                if (typed) config[k] = Coerce(f, raw).Value;
                else if (edit && reenter && wasSet) errors[k] = "reenter";
                else if (f.Bool("required") && !(edit && wasSet) && !(authorized && f.Bool("from_auth"))) errors[k] = "required";
                continue;
            }
            var (v, ok) = Coerce(f, raw);
            if (!ok)
            {
                errors[k] = "number";
                continue;
            }
            if (f.Bool("required") && f.Str("type") != "bool" && IsEmpty(v))
            {
                errors[k] = "required";
                continue;
            }
            if (!edit)
            {
                if (v != null) config[k] = v;
            }
            else
            {
                var before = original != null && original.Has(k) ? original[k] : DefaultOf(f);
                if (!Same(v ?? "", before)) config[k] = v;
            }
        }
        return (config, errors);
    }

    /// <summary>交互授权前要提交的配置：只取可见的非密钥、非 from_auth 字段</summary>
    public static JObj AuthPrefill(IList<JObj> fields, IDictionary<string, object?> values)
    {
        var o = new JObj();
        foreach (var f in VisibleFields(fields, values))
        {
            if (f.Bool("from_auth")) continue;
            values.TryGetValue(f.Str("key"), out var raw);
            var (v, _) = Coerce(f, raw);
            if (v != null && !IsEmpty(v)) o[f.Str("key")] = v;
        }
        return o;
    }

    /// <summary>当前登录方式是否需要交互授权</summary>
    public static bool NeedsInteractiveAuth(JObj driver, IDictionary<string, object?> values)
    {
        var auth = driver.ObjOrEmpty("auth");
        var modes = auth.Strs("modes");
        if (modes.Count == 0) return false;
        var mf = auth.Str("mode_field");
        if (mf.Length == 0) return true;
        var f = driver.ArrOrEmpty("fields").Objs().FirstOrDefault(x => x.Str("key") == mf);
        var v = values.TryGetValue(mf, out var have) ? have : f != null ? DefaultOf(f) : null;
        return modes.Contains(S(v)) && LoginKind(driver, S(v)) != "none";
    }

    /// <summary>当前登录方式是否需要内嵌浏览器（AuthInfo.WebViewModes）</summary>
    public static bool IsWebViewMode(JObj driver, IDictionary<string, object?> values)
    {
        var auth = driver.ObjOrEmpty("auth");
        var mf = auth.Str("mode_field");
        if (mf.Length == 0) return false;
        var f = driver.ArrOrEmpty("fields").Objs().FirstOrDefault(x => x.Str("key") == mf);
        var v = values.TryGetValue(mf, out var have) ? have : f != null ? DefaultOf(f) : null;
        return auth.Strs("webview_modes").Contains(S(v));
    }

    /// <summary>当前选中的登录方式（没有 mode_field 时为唯一的方式）</summary>
    public static string CurrentMode(JObj driver, IDictionary<string, object?> values)
    {
        var auth = driver.ObjOrEmpty("auth");
        var mf = auth.Str("mode_field");
        if (mf.Length == 0) return auth.Strs("modes").FirstOrDefault() ?? "";
        var f = driver.ArrOrEmpty("fields").Objs().FirstOrDefault(x => x.Str("key") == mf);
        var v = values.TryGetValue(mf, out var have) ? have : f != null ? DefaultOf(f) : null;
        return S(v);
    }

    /// <summary>
    /// 登录按钮的种类（docs/desktop.md §6.1.1，按钮文字随方式变化）：web 内嵌官方登录页、cookie 粘贴 Cookie、token 粘贴令牌、
    /// qr 扫码、device 设备码、auth（授权）、none（这种方式不需要交互登录）。优先用 AuthInfo.mode_actions，
    /// 旧内核没有它时按方式的值与 webview_modes 推断，不为某个驱动写死。
    /// </summary>
    public static string LoginKind(JObj driver, string mode)
    {
        // 内核给了 AuthInfo.mode_actions 时以它为准（2026-12-05 起）；没有该键时沿用按方式名推断
        if (driver.ObjOrEmpty("auth").Obj("mode_actions") is { } actions && actions.Has(mode))
        {
            switch (actions.Str(mode))
            {
                case "qrcode": return "qr";
                case "webview": return "web";
                case "paste_cookie": return "cookie";
                case "paste_token": return "token";
                case "device": return "device";
                case "authorize": return "auth";
                case "none": return "none";
            }
        }
        var m = mode.ToLowerInvariant();
        if (driver.ObjOrEmpty("auth").Strs("webview_modes").Contains(mode)) return "web";
        if (m.Contains("cookie")) return "cookie";
        if (m.Contains("token")) return "token";
        if (m.Contains("qr")) return "qr";
        if (m.Contains("device")) return "device";
        return "auth";
    }

    /// <summary>内核是否支持「编辑时换了登录方式直接登录」（login/start 带 config；与 mode_actions 同批加入，以它判断）</summary>
    public static bool SupportsLoginWithConfig(JObj driver) => driver.ObjOrEmpty("auth").Obj("mode_actions") != null;

    /// <summary>已保存配置里的账号显示名（DriverInfo.account_field 对应的值）；没有时为空串</summary>
    public static string SavedAccount(JObj driver, JObj? config)
    {
        var k = driver.Str("account_field");
        if (k.Length == 0 || config == null || !config.Has(k)) return "";
        var v = config[k];
        return v is string s ? s.Trim() : "";
    }

    /// <summary>表单里要画成输入框的字段：from_auth 字段一律不画（由登录流程写入，docs/drivers.md §3.3）</summary>
    public static bool Editable(JObj f) => !f.Bool("from_auth");

    /// <summary>存储名（spec §7）：字母数字、汉字、_ . -，1～64 个字符</summary>
    public static bool ValidStorageName(string name)
    {
        var runes = new List<int>();
        for (var i = 0; i < name.Length; i++)
        {
            if (char.IsHighSurrogate(name[i]) && i + 1 < name.Length) { runes.Add(char.ConvertToUtf32(name[i], name[i + 1])); i++; }
            else runes.Add(name[i]);
        }
        if (runes.Count is < 1 or > 64 || name == "." || name == "..") return false;
        return runes.All(c => c is >= 'a' and <= 'z' or >= 'A' and <= 'Z' or >= '0' and <= '9' or '_' or '.' or '-'
            || c is >= 0x4E00 and <= 0x9FFF || c is >= 0x3400 and <= 0x4DBF || c is >= 0x20000 and <= 0x2EBEF);
    }

    /// <summary>轮询间隔：poll_after 可能是 Go Duration 纳秒、毫秒或秒（同 Web lib/format.ts pollDelayMs），夹在 1～10 秒</summary>
    public static int PollDelayMs(object? v)
    {
        var n = Json.AsNumber(v);
        if (n <= 0) return 2000;
        double s = n >= 1_000_000 ? n / 1e9 : n >= 100 ? n / 1000 : n;
        return (int)(Math.Min(10, Math.Max(1, s)) * 1000);
    }
}

/// <summary>AI 客户端的 MCP 接入片段（spec §13.1；与内核 internal/cliclient/snippets.go 逐字一致）</summary>
internal static class McpSnippets
{
    internal sealed record Snippet(string Client, string WhereZh, string WhereEn, string Text);

    private const string Name = "lemuni-drive";

    /// <summary>url 非空时生成远程 HTTP 接入，否则生成本机 stdio 接入（exe 为本机内核路径）</summary>
    public static List<Snippet> Make(string exe, string? dataDir, string token, string? url)
    {
        if (!string.IsNullOrEmpty(url))
        {
            var tok = token.Length == 0 ? "<MCP 令牌>" : token;
            var auth = "Bearer " + tok;
            return new List<Snippet>
            {
                new("Claude Code", "终端执行", "Run in a terminal", $"claude mcp add --transport http {Name} {ShellQuote(url!)} --header {ShellQuote("Authorization: " + auth)}"),
                new("Cursor", "~/.cursor/mcp.json", "~/.cursor/mcp.json", GoJson(M("mcpServers", M(Name, M("url", url, "headers", M("Authorization", auth)))))),
                new("Codex", "~/.codex/config.toml（令牌放环境变量 LEMUNI_MCP_TOKEN）", "~/.codex/config.toml (token in the LEMUNI_MCP_TOKEN environment variable)",
                    $"[mcp_servers.{Name}]\nurl = {GoString(url!)}\nbearer_token_env_var = \"LEMUNI_MCP_TOKEN\"\n"),
                new("VS Code", ".vscode/mcp.json", ".vscode/mcp.json", GoJson(M("servers", M(Name, M("type", "http", "url", url, "headers", M("Authorization", auth)))))),
            };
        }
        var args = new List<object?> { "mcp" };
        if (!string.IsNullOrEmpty(dataDir))
        {
            args.Add("--data");
            args.Add(dataDir);
        }
        var cmd = exe.Length == 0 ? "lemuni-drive" : exe;
        var stdio = M("command", cmd, "args", args);
        var vscode = M("type", "stdio", "command", cmd, "args", args);
        if (token.Length > 0)
        {
            stdio["env"] = M("LEMUNI_MCP_TOKEN", token);
            vscode["env"] = M("LEMUNI_MCP_TOKEN", token);
        }
        var t = new StringBuilder();
        t.Append($"[mcp_servers.{Name}]\ncommand = {GoString(cmd)}\nargs = [");
        t.Append(string.Join(", ", args.Select(a => GoString((string)a!))));
        t.Append("]\n");
        if (token.Length > 0) t.Append($"env = {{ LEMUNI_MCP_TOKEN = {GoString(token)} }}\n");
        var claude = $"claude mcp add {Name}";
        if (token.Length > 0) claude += " -e " + ShellQuote("LEMUNI_MCP_TOKEN=" + token);
        claude += $" -- {ShellQuote(cmd)} " + string.Join(" ", args.Select(a => ShellQuote((string)a!)));
        return new List<Snippet>
        {
            new("Claude Code", "终端执行", "Run in a terminal", claude),
            new("Cursor", "~/.cursor/mcp.json", "~/.cursor/mcp.json", GoJson(M("mcpServers", M(Name, stdio)))),
            new("Codex", "~/.codex/config.toml", "~/.codex/config.toml", t.ToString()),
            new("Claude Desktop", "claude_desktop_config.json", "claude_desktop_config.json", GoJson(M("mcpServers", M(Name, stdio)))),
            new("VS Code", ".vscode/mcp.json", ".vscode/mcp.json", GoJson(M("servers", M(Name, vscode)))),
        };
    }

    private static SortedDictionary<string, object?> M(params object?[] kv)
    {
        var d = new SortedDictionary<string, object?>(StringComparer.Ordinal);
        for (var i = 0; i + 1 < kv.Length; i += 2) d[(string)kv[i]!] = kv[i + 1];
        return d;
    }

    /// <summary>与 Go 的 json.MarshalIndent(v, "", "  ") 一致：map 键排序、两个空格缩进、HTML 字符转义</summary>
    public static string GoJson(object? v)
    {
        var sb = new StringBuilder();
        Write(sb, v, 0);
        return sb.ToString();
    }

    private static void Write(StringBuilder sb, object? v, int indent)
    {
        switch (v)
        {
            case null: sb.Append("null"); break;
            case string s: sb.Append(GoString(s)); break;
            case SortedDictionary<string, object?> d:
                if (d.Count == 0) { sb.Append("{}"); break; }
                sb.Append("{\n");
                var i = 0;
                foreach (var kv in d)
                {
                    sb.Append(' ', (indent + 1) * 2).Append(GoString(kv.Key)).Append(": ");
                    Write(sb, kv.Value, indent + 1);
                    if (++i < d.Count) sb.Append(',');
                    sb.Append('\n');
                }
                sb.Append(' ', indent * 2).Append('}');
                break;
            case List<object?> a:
                if (a.Count == 0) { sb.Append("[]"); break; }
                sb.Append("[\n");
                for (var j = 0; j < a.Count; j++)
                {
                    sb.Append(' ', (indent + 1) * 2);
                    Write(sb, a[j], indent + 1);
                    if (j < a.Count - 1) sb.Append(',');
                    sb.Append('\n');
                }
                sb.Append(' ', indent * 2).Append(']');
                break;
            default: sb.Append(GoString(v.ToString() ?? "")); break;
        }
    }

    /// <summary>Go encoding/json 的字符串写法（转义 &lt; &gt; &amp; 与 U+2028 / U+2029）</summary>
    public static string GoString(string s)
    {
        var sb = new StringBuilder("\"");
        foreach (var c in s)
        {
            switch (c)
            {
                case '"': sb.Append("\\\""); break;
                case '\\': sb.Append("\\\\"); break;
                case '\n': sb.Append("\\n"); break;
                case '\r': sb.Append("\\r"); break;
                case '\t': sb.Append("\\t"); break;
                case '<': sb.Append("\\u003c"); break;
                case '>': sb.Append("\\u003e"); break;
                case '&': sb.Append("\\u0026"); break;
                case (char)0x2028: sb.Append("\\u2028"); break;
                case (char)0x2029: sb.Append("\\u2029"); break;
                default:
                    if (c < 0x20) sb.Append("\\u00").Append(((int)c).ToString("x2", CultureInfo.InvariantCulture));
                    else sb.Append(c);
                    break;
            }
        }
        return sb.Append('"').ToString();
    }

    /// <summary>POSIX shell 单引号（只含安全字符时原样返回）</summary>
    public static string ShellQuote(string s)
    {
        if (s.Length > 0 && s.All(r => r is >= 'a' and <= 'z' or >= 'A' and <= 'Z' or >= '0' and <= '9' || "-_./:=@,+".IndexOf(r) >= 0)) return s;
        return "'" + s.Replace("'", "'\\''") + "'";
    }
}
