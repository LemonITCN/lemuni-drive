using System.IO;
using System.Text;

namespace LemuniDrive;

// ---------- 被测代码依赖的界面部分的替身 ----------

internal static class L
{
    public static string Lang = "zh-CN";
    public static bool IsZh => Lang == "zh-CN";
    public static string T(string key, params object?[] kv) => key;
}

internal static class AppInfo
{
    public static string Version => "0.0.0-test";
}

internal static class Paths
{
    public static string DefaultDataDir => IOPath.Combine(Path.GetTempPath(), "LemuniDrive");
}

internal static class Log
{
    public static void Info(string s) { }
    public static void Error(string s) => Console.Error.WriteLine("log: " + s);
}

internal sealed class Api
{
    public static readonly Api Local = new();
    public string Target(string path) => "/api/v1" + path;
}

internal static class Program
{
    private static int failed;
    private static int passed;

    private static void Check(bool cond, string what)
    {
        if (cond) passed++;
        else
        {
            failed++;
            Console.Error.WriteLine("失败：" + what);
        }
    }

    private static void Eq<T>(T got, T want, string what) => Check(Equals(got, want), $"{what}：得到 {got}，应为 {want}");

    private static int Main(string[] args)
    {
        // 调试用：lemuni-drive-windows/Tests -- qr <文本> <输出.pbm> 输出二维码图像，方便用别的解码器核对
        if (args.Length == 3 && args[0] == "qr")
        {
            WritePbm(QrCode.EncodeText(args[1]), args[2]);
            return 0;
        }
        JsonTests();
        QrTests();
        HttpTests();
        SseTests();
        DriverFormTests();
        SnippetTests();
        FormatTests();
        BrowseTests();
        LoginKindTests();
        ShareTests();
        DeleteTests();
        PlayTests();
        LinkTests();
        Console.WriteLine($"通过 {passed}，失败 {failed}");
        return failed == 0 ? 0 : 1;
    }

    private static void WritePbm(QrCode qr, string file)
    {
        const int scale = 8, quiet = 4;
        var px = (qr.Size + quiet * 2) * scale;
        var sb = new StringBuilder();
        sb.Append("P1\n").Append(px).Append(' ').Append(px).Append('\n');
        for (var y = 0; y < px; y++)
        {
            for (var x = 0; x < px; x++) sb.Append(qr[x / scale - quiet, y / scale - quiet] ? "1 " : "0 ");
            sb.Append('\n');
        }
        File.WriteAllText(file, sb.ToString());
    }

    private static void JsonTests()
    {
        var o = Json.Parse("{\"a\":1,\"b\":[true,null,\"x\\u00e9\\n\"],\"c\":{\"d\":-1.5e2}}") as JObj;
        Check(o != null, "JSON 解析出对象");
        Eq(o!.Int("a"), 1, "数字");
        Eq(o.ArrOrEmpty("b").Count, 3, "数组长度");
        Eq(Json.AsString(o.ArrOrEmpty("b")[2]), "xé\n", "转义");
        Eq(o.ObjOrEmpty("c").Num("d"), -150.0, "科学计数");
        Eq(Json.Stringify(Json.O("k", "a\"b", "n", 3, "z", null)), "{\"k\":\"a\\\"b\",\"n\":3,\"z\":null}", "生成");
        Check(!Json.TryParse("{\"a\":", out _), "不完整 JSON 解析失败");
    }

    private static void QrTests()
    {
        var q = QrCode.EncodeText("HELLO WORLD");
        Eq(q.Version, 1, "短文本版本 1");
        Eq(q.Size, 21, "版本 1 边长");
        // 三个定位图形的角与中心
        Check(q[0, 0] && q[6, 6] && q[3, 3] && !q[1, 1] && q[20, 0] && q[0, 20], "定位图形");
        Check(!q[7, 0] && !q[0, 7], "定位图形外的分隔带");
        // 定时图形
        Check(q[8, 6] && !q[9, 6] && q[10, 6], "水平定时图形");
        Check(q[8, 21 - 8], "固定深色模块");
        var url = "https://openapi.baidu.com/device?code=ABCD-EFGH&display=page&scope=basic,netdisk&state=" + new string('x', 120);
        var big = QrCode.EncodeText(url);
        Check(big.Version >= 7, "长文本用到带版本信息的版本");
        Eq(big.Size, big.Version * 4 + 17, "边长");
        var huge = QrCode.EncodeText(new string('a', 2000));
        Check(huge.Version is > 30 and <= 40, "2000 字节在版本 31～40 之间");
        var threw = false;
        try { QrCode.EncodeText(new string('a', 3000)); }
        catch (ArgumentException) { threw = true; }
        Check(threw, "超出容量报错");
    }

    private static async Task<string> ReadAll(Stream s)
    {
        var ms = new MemoryStream();
        var buf = new byte[7];
        int n;
        while ((n = await s.ReadAsync(buf, 0, buf.Length)) > 0) ms.Write(buf, 0, n);
        return Encoding.UTF8.GetString(ms.ToArray());
    }

    private static void HttpTests()
    {
        var raw = "HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 OK\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\nX-A: 1\r\nX-A: 2\r\n\r\n4\r\n{\"a\"\r\n7;ext=1\r\n:\"中\"}\r\n0\r\nTrailer: x\r\n\r\n";
        var r = new BufferedPipeReader(new MemoryStream(Encoding.UTF8.GetBytes(raw)));
        var head = PipeHttp.ReadHeadAsync(r, CancellationToken.None).GetAwaiter().GetResult();
        Eq(head.Status, 200, "跳过 100 Continue");
        Eq(head.Header("x-a"), "1, 2", "重复响应头合并");
        var body = ReadAll(new ChunkedStream(r)).GetAwaiter().GetResult();
        Eq(body, "{\"a\":\"中\"}", "chunked 正文");

        var raw2 = "HTTP/1.1 404 Not Found\r\nContent-Length: 5\r\n\r\nhelloEXTRA";
        var r2 = new BufferedPipeReader(new MemoryStream(Encoding.UTF8.GetBytes(raw2)));
        var h2 = PipeHttp.ReadHeadAsync(r2, CancellationToken.None).GetAwaiter().GetResult();
        Eq(h2.Status, 404, "状态码");
        Eq(ReadAll(new LengthStream(r2, h2.ContentLength)).GetAwaiter().GetResult(), "hello", "Content-Length 正文");

        var r3 = new BufferedPipeReader(new MemoryStream(Encoding.UTF8.GetBytes("HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\nshort")));
        var h3 = PipeHttp.ReadHeadAsync(r3, CancellationToken.None).GetAwaiter().GetResult();
        var threw = false;
        try { ReadAll(new LengthStream(r3, h3.ContentLength)).GetAwaiter().GetResult(); }
        catch (ChannelException) { threw = true; }
        Check(threw, "正文不完整时报错");
    }

    private static void SseTests()
    {
        var p = new SseParser();
        var all = new List<(string, string)>();
        var bytes = Encoding.UTF8.GetBytes(": keepalive\n\nevent: task.progress\ndata: {\"id\":\"t1\",\n data2\ndata: \"n\":\"中\"}\r\n\r\ndata: x\n\n");
        // 一个字节一个字节地喂，验证多字节字符被拆开时不出错
        foreach (var b in bytes) all.AddRange(p.Feed(new[] { b }, 1));
        Eq(all.Count, 2, "SSE 帧数");
        Eq(all[0].Item1, "task.progress", "事件类型");
        Eq(all[0].Item2, "{\"id\":\"t1\",\n\"n\":\"中\"}", "多行 data");
        Eq(all[1].Item1, "message", "默认事件类型");
    }

    private static void DriverFormTests()
    {
        var fields = (Json.Parse("""
        [
          {"key":"login_mode","type":"select","options":[{"value":"qrcode"},{"value":"cookie"}]},
          {"key":"cookie","type":"password","secret":true,"required":true,"show_if":{"login_mode":["cookie","web"]}},
          {"key":"endpoint","type":"string","required":true,"endpoint":true},
          {"key":"secret_key","type":"password","secret":true,"required":true},
          {"key":"port","type":"number"},
          {"key":"refresh_token","type":"string","from_auth":true,"secret":true,"required":true}
        ]
        """) as JArr)!.Objs().ToList();
        var v = DriverForm.InitialValues(fields);
        Eq(Json.AsString(v["login_mode"]), "qrcode", "select 默认第一项");
        Check(!DriverForm.Visible(fields[1], v, fields), "show_if 隐藏");
        v["login_mode"] = "cookie";
        Check(DriverForm.Visible(fields[1], v, fields), "show_if 数组任一相等");
        v["port"] = "abc";
        var (_, errs) = DriverForm.Build(fields, v, false);
        Eq(errs.GetValueOrDefault("port"), "number", "数字校验");
        Eq(errs.GetValueOrDefault("endpoint"), "required", "必填");
        Eq(errs.GetValueOrDefault("cookie"), "required", "密钥必填");
        Check(!errs.ContainsKey("refresh_token"), "from_auth 字段留空不报错");
        var original = Json.O("login_mode", "cookie", "endpoint", "https://a", "secret_key", Json.O("set", true), "cookie", Json.O("set", true));
        var ev = DriverForm.InitialValues(fields, original);
        Eq(Json.AsString(ev["secret_key"]), "", "编辑时密钥留空");
        var (cfg, e2) = DriverForm.Build(fields, ev, true, original);
        Eq(e2.Count, 0, "编辑不改密钥不报错");
        Eq(cfg.Count, 0, "编辑没改动不提交");
        ev["endpoint"] = "https://b";
        var (cfg3, e3) = DriverForm.Build(fields, ev, true, original);
        Eq(e3.GetValueOrDefault("secret_key"), "reenter", "改地址要求重新输入密钥");
        Eq(cfg3.Str("endpoint"), "https://b", "提交改过的字段");
        Check(DriverForm.ValidStorageName("百度网盘_2"), "合法存储名");
        Check(!DriverForm.ValidStorageName("a/b") && !DriverForm.ValidStorageName("..") && !DriverForm.ValidStorageName(""), "非法存储名");
        Eq(DriverForm.PollDelayMs(2000000000.0), 2000, "纳秒");
        Eq(DriverForm.PollDelayMs(1500.0), 1500, "毫秒");
        Eq(DriverForm.PollDelayMs(30.0), 10000, "秒且上限 10");
        // 登录按钮的种类随登录方式变化（docs/desktop.md §6.1.1），只按方式的值与 webview_modes 判断
        var drv = (Json.Parse("""
        {"id":"x","account_field":"username",
         "auth":{"modes":["web_qrcode","web_login","paste_cookie","openapi_device","paste_token","auth_code","oauth_web"],"mode_field":"login_mode","webview_modes":["web_login","oauth_web"]},
         "fields":[{"key":"login_mode","type":"select","default":"web_qrcode","options":[{"value":"web_qrcode"},{"value":"paste_cookie"}]},
                   {"key":"cookie","type":"textarea","secret":true,"from_auth":true},
                   {"key":"username","type":"text","from_auth":true},
                   {"key":"root_path","type":"path"}]}
        """) as JObj)!;
        Eq(DriverForm.LoginKind(drv, "web_qrcode"), "qr", "扫码");
        Eq(DriverForm.LoginKind(drv, "open_qrcode"), "qr", "开放平台扫码");
        Eq(DriverForm.LoginKind(drv, "web_login"), "web", "内嵌官方登录页");
        Eq(DriverForm.LoginKind(drv, "oauth_web"), "web", "webview_modes 优先");
        Eq(DriverForm.LoginKind(drv, "paste_cookie"), "cookie", "粘贴 Cookie");
        Eq(DriverForm.LoginKind(drv, "paste_token"), "token", "粘贴令牌");
        Eq(DriverForm.LoginKind(drv, "openapi_device"), "device", "设备码");
        Eq(DriverForm.LoginKind(drv, "device_code"), "device", "设备码 2");
        Eq(DriverForm.LoginKind(drv, "auth_code"), "auth", "授权码");
        var dv = DriverForm.InitialValues(drv.ArrOrEmpty("fields").Objs().ToList());
        Eq(DriverForm.CurrentMode(drv, dv), "web_qrcode", "默认登录方式");
        dv["login_mode"] = "paste_cookie";
        Eq(DriverForm.CurrentMode(drv, dv), "paste_cookie", "选中的登录方式");
        Eq(DriverForm.SavedAccount(drv, Json.O("username", " alice ", "cookie", Json.O("set", true))), "alice", "已保存的账号名");
        Eq(DriverForm.SavedAccount(drv, Json.O("cookie", Json.O("set", true))), "", "没有账号名");
        Eq(DriverForm.SavedAccount(Json.O("id", "y"), Json.O("username", "a")), "", "驱动没有声明 account_field");
        var df = drv.ArrOrEmpty("fields").Objs().ToList();
        Check(!DriverForm.Editable(df[1]) && !DriverForm.Editable(df[2]) && DriverForm.Editable(df[3]) && DriverForm.Editable(df[0]), "from_auth 字段（含密钥）不画输入框");
        var single = (Json.Parse("""{"auth":{"modes":["auth_code"]},"fields":[]}""") as JObj)!;
        Eq(DriverForm.CurrentMode(single, new Dictionary<string, object?>()), "auth_code", "只有一种方式");
    }

    private static void SnippetTests()
    {
        var s = McpSnippets.Make(@"C:\Program Files\LemuniDrive\lemuni-drive-core.exe", null, "lmd_abc", null);
        Eq(s.Count, 5, "本机片段数");
        Eq(s[0].Text, "claude mcp add lemuni-drive -e LEMUNI_MCP_TOKEN=lmd_abc -- 'C:\\Program Files\\LemuniDrive\\lemuni-drive-core.exe' mcp", "Claude Code 片段");
        Eq(s[1].Text, "{\n  \"mcpServers\": {\n    \"lemuni-drive\": {\n      \"args\": [\n        \"mcp\"\n      ],\n      \"command\": \"C:\\\\Program Files\\\\LemuniDrive\\\\lemuni-drive-core.exe\",\n      \"env\": {\n        \"LEMUNI_MCP_TOKEN\": \"lmd_abc\"\n      }\n    }\n  }\n}", "Cursor 片段（Go MarshalIndent 格式）");
        var r = McpSnippets.Make("", null, "", "https://d.example.com/mcp?a=1&b=2");
        Eq(r.Count, 4, "远程片段数");
        Check(r[1].Text.Contains("\\u0026"), "& 按 Go 转义");
        Check(r[0].Text.Contains("'Authorization: Bearer <MCP 令牌>'"), "没有令牌时的占位");
    }

    private static JObj E(string name, bool dir = false, long size = 0, string mod = "", string kind = "") =>
        Json.O("name", name, "path", "/S/" + name, "is_dir", dir, "size", size, "mod_time", mod, "kind", kind.Length > 0 ? kind : null);

    private static void BrowseTests()
    {
        // 自然排序：数字按数值，不区分大小写
        Check(Browse.NaturalCompare("file2", "file10") < 0, "自然排序 file2 < file10");
        Check(Browse.NaturalCompare("File10", "file9") > 0, "自然排序不区分大小写");
        Check(Browse.NaturalCompare("a", "a1") < 0, "前缀短的在前");
        Eq(Browse.NaturalCompare("x007", "x7"), 0, "前导零相同数值");

        var items = new List<JObj>
        {
            E("b.txt", size: 30, mod: "2026-01-02T00:00:00Z"),
            E("A", dir: true, mod: "2025-01-01T00:00:00Z"),
            E("a10.txt", size: 10, mod: "2026-03-01T00:00:00Z"),
            E("a2.txt", size: 20, mod: "2024-01-01T00:00:00Z"),
            E(".env", size: 1),
            E("z", dir: true),
        };
        var byName = Browse.Sort(items, "name", false).Select(x => x.Str("name")).ToList();
        Eq(string.Join(",", byName), "A,z,.env,a2.txt,a10.txt,b.txt", "按名字：目录在前，自然排序");
        var bySizeDesc = Browse.Sort(items, "size", true).Select(x => x.Str("name")).ToList();
        Eq(string.Join(",", bySizeDesc), "z,A,b.txt,a2.txt,a10.txt,.env", "按大小倒序：目录仍在前");
        var byMod = Browse.Sort(items, "modified", false).Select(x => x.Str("name")).Skip(2).ToList();
        Eq(string.Join(",", byMod), ".env,a2.txt,b.txt,a10.txt", "按修改时间：没有时间的最早");
        Eq(Browse.Filter(items, false).Count, 5, "隐藏点开头的文件");
        Eq(Browse.Filter(items, true).Count, 6, "显示隐藏文件");
        Check(!Browse.IsHidden(E(".x", kind: "storage")), "存储条目不算隐藏");

        // 扩展名
        Eq(Browse.Ext("Report.PDF"), "pdf", "扩展名小写");
        Eq(Browse.Ext(".gitignore"), "", "点开头无扩展名");
        Eq(Browse.Ext("a."), "", "点结尾无扩展名");
        Eq(Browse.DisplayName("a.tar.gz", false, false), "a.tar", "隐藏扩展名只去最后一段");
        Eq(Browse.DisplayName("dir.v2", true, false), "dir.v2", "目录不去扩展名");
        Eq(Browse.DisplayName("a.txt", false, true), "a.txt", "显示扩展名");
        Eq(Browse.TagText("movie.mpeg2x"), "MPEG", "标签最多 4 个字符");

        // 类型与颜色
        Eq(Browse.FileKind("x.xlsx", false), "sheet", "表格");
        Eq(Browse.FileKind("x.pdf", false), "pdf", "PDF");
        Eq(Browse.FileKind("x.unknown", false), "file", "未知类型");
        Eq(Browse.FileKind("x.pdf", true), "folder", "目录");
        Eq(Browse.KindColor("pdf", false), "#D9493D", "PDF 红");
        Check(Browse.KindColor("doc", true) != Browse.KindColor("doc", false), "深色下颜色不同");

        // 卡片排布：最小宽度 size，拉伸占满
        var l = Browse.Layout(1000, 150, 20, 54);
        Eq(l.Columns, 6, "1000 宽 150 卡片 6 列");
        Check(l.CardWidth >= 150 && l.CardWidth < 170, "卡片拉伸到不小于 150");
        Eq(l.Rows, 4, "20 项 6 列 4 行");
        Eq(l.ThumbHeight, Math.Round(l.CardWidth * 3 / 4), "缩略图 4:3");
        Eq(l.HitTest(l.X(7) + 5, l.Y(7) + 5, 20), 7, "命中第 8 张");
        Eq(l.HitTest(l.X(7) + l.CardWidth + 2, l.Y(7) + 5, 20), -1, "卡片间隙不命中");
        Eq(l.HitTest(l.X(0) + 5, l.Y(0) + 5, 0), -1, "空列表不命中");
        var (f, la) = l.RowsIn(l.Y(6), l.Y(12) + 1);
        Eq(f, 1, "可见第一行");
        Eq(la, 2, "可见最后一行");
        Eq(Browse.Layout(80, 240, 3, 54).Columns, 1, "太窄时至少 1 列");
        Eq(Browse.ClampCard(20), 96.0, "卡片最小 96");
        Eq(Browse.ClampCard(999), 240.0, "卡片最大 240");

        // 视图状态
        var vs = ViewState.FromJson(Json.O("view", "list", "sort", "size", "desc", true, "size", 500), new ViewState());
        Eq(vs.View, "list", "视图");
        Eq(vs.Size, 240.0, "大小夹到范围");
        Eq(ViewState.FromJson(Json.O("view", "bogus", "sort", "bogus"), new ViewState { View = "cards" }).Sort, "name", "未知排序键用默认");
        Check(vs.SameAs(ViewState.FromJson(vs.ToJson(), new ViewState())), "视图状态往返");

        // 路径、账号型存储、标签标题、重名
        Eq(Browse.StorageOf("/Baidu/a/b"), "Baidu", "存储名");
        Eq(Browse.StorageOf("/"), "", "根目录无存储");
        Eq(Browse.StorageRoot("/Baidu/a"), "/Baidu", "存储根");
        Check(Browse.IsAccountDriver("cos_account") && Browse.IsAccountDriver("s3_account") && !Browse.IsAccountDriver("cos"), "账号型驱动");
        Eq(Browse.TabTitle("/Baidu/书/电子书", "全部"), "Baidu · 电子书", "标签标题");
        Eq(Browse.TabTitle("/Baidu", "全部"), "Baidu", "存储根标题");
        Eq(Browse.TabTitle("/", "全部"), "全部", "根目录标题");
        Eq(Browse.UniqueName("a.txt", new HashSet<string> { "a.txt", "a (2).txt" }), "a (3).txt", "保留两者的新名字");
        Eq(Browse.UniqueName("dir", new HashSet<string> { "x" }), "dir", "没重名不改");
        Check(Browse.IsInside("/S/a/b", "/S/a") && Browse.IsInside("/S/a", "/S/a") && !Browse.IsInside("/S/ab", "/S/a"), "复制到自身里面");

        // 品牌方块与强调色
        Eq(Browse.Brand("baidu", "x", true).Abbr, "百", "百度缩写");
        Eq(Browse.Brand("unknown", "my drive", true).Abbr, "M", "未知驱动取名字首字");
        Eq(Browse.Brand("unknown", "我的盘", true).Abbr, "我", "中文名首字");
        Eq(Browse.AccentPalette("green", false).Accent, "#2F9E57", "默认柠檬绿");
        Eq(Browse.AccentPalette("nope", true).Accent, "#4CC277", "未知强调色用柠檬绿");
        foreach (var id in Browse.AccentIds)
            foreach (var dark in new[] { false, true })
            {
                var (a, soft, ink) = Browse.AccentPalette(id, dark);
                Check(a.Length == 7 && soft.Length == 7 && ink.Length == 7, $"强调色 {id} 三件套齐全");
                // 选中底色上的选中文字要够对比（WCAG 4.5:1）
                Check(Contrast(soft, ink) >= 4.5, $"强调色 {id}{(dark ? " 深色" : "")} 选中文字可读（{Contrast(soft, ink):0.0}）");
            }
    }

    private static double Lum(string hex)
    {
        double C(int i)
        {
            var v = Convert.ToInt32(hex.Substring(i, 2), 16) / 255.0;
            return v <= 0.03928 ? v / 12.92 : Math.Pow((v + 0.055) / 1.055, 2.4);
        }
        return 0.2126 * C(1) + 0.7152 * C(3) + 0.0722 * C(5);
    }

    private static double Contrast(string a, string b)
    {
        var x = Lum(a);
        var y = Lum(b);
        return (Math.Max(x, y) + 0.05) / (Math.Min(x, y) + 0.05);
    }

    private static JObj SE(string path, bool dir, long size = -1) => Json.O("path", path, "name", UPath.Base(path), "is_dir", dir, "size", size);

    private static JObj DI(string path, string mode, bool purge = true) => Json.O("path", path, "mode", mode, "days", 30, "can_purge", purge);

    private static void DeleteTests()
    {
        // 接口失败：两个按钮都给，不显示 i
        var p = DeletePlan.From(null);
        Check(!p.Known && p.CanTrash && p.CanPurge && !p.Emulated, "删除：未知模式两个按钮、无 i");
        // 自带回收站
        p = DeletePlan.From(Json.O("mode", "native", "days", 30, "can_purge", true, "items", Json.A(DI("/Baidu/a.txt", "native"))));
        Check(p.CanTrash && p.CanPurge && !p.Emulated, "删除：native 无 i");
        Eq(p.Days, 30, "删除：保留天数");
        // 模拟回收站：有 i，不点名存储
        p = DeletePlan.From(Json.O("mode", "emulated", "days", 7, "can_purge", true, "items", Json.A(DI("/S3/a", "emulated"), DI("/S3/b", "emulated"))));
        Check(p.Emulated && p.EmulatedStorages.Count == 0, "删除：emulated 有 i、不点名");
        // 回收站关闭：只有彻底删除
        p = DeletePlan.From(Json.O("mode", "off", "days", 0, "can_purge", true, "items", Json.A(DI("/S3/a", "off"))));
        Check(!p.CanTrash && p.CanPurge && !p.Emulated && p.Off, "删除：off 只有彻底删除");
        // 没有 purge 权限
        p = DeletePlan.From(Json.O("mode", "native", "days", 30, "can_purge", false, "items", Json.A(DI("/Baidu/a", "native", false))));
        Check(p.CanTrash && !p.CanPurge, "删除：can_purge=false 不显示彻底删除");
        p = DeletePlan.From(Json.O("mode", "off", "days", 0, "can_purge", false, "items", Json.A(DI("/S3/a", "off", false))));
        Check(p.Nothing, "删除：关闭且无 purge 只能取消");
        // mixed：点名用模拟回收站的存储，去重，最多 3 个
        p = DeletePlan.From(Json.O("mode", "mixed", "days", 30, "can_purge", true, "items", Json.A(
            DI("/Baidu/a", "native"), DI("/S3/a", "emulated"), DI("/S3/b", "emulated"), DI("/COS/x", "emulated"), DI("/R2/y", "emulated"), DI("/B2/z", "emulated"))));
        Check(p.Emulated, "删除：mixed 有 emulated 条目显示 i");
        Eq(p.NameList("、"), "S3、COS、R2", "删除：mixed 点名前 3 个存储");
        Eq(p.EmulatedStorageCount, 4, "删除：mixed 存储总数");
        Check(p.NamesTruncated, "删除：超过 3 个时截断");
        // mixed 但没有 emulated 条目：不显示 i
        p = DeletePlan.From(Json.O("mode", "mixed", "days", 30, "can_purge", true, "items", Json.A(DI("/Baidu/a", "native"), DI("/Ali/b", "native"))));
        Check(!p.Emulated, "删除：mixed 全 native 无 i");
        Eq(DeletePlan.StorageOf("/Workspace/Docs/a.txt"), "Workspace", "删除：路径取存储名");
    }

    private static void ShareTests()
    {
        // ---------- 勾选树 ----------
        var t = new ShareTree("/");
        t.AddPage(t.Root, new[] { SE("/a", true), SE("/b.txt", false, 100), SE("/c.zip", false, 50) }, "");
        Eq(t.Root.Children.Count, 3, "分享树第一页");
        Check(t.Selection().Empty, "初始未选");
        t.SetAll(true);
        var s = t.Selection();
        Check(s.All, "全选时 all");
        Eq(s.Files, 2, "全选时文件数（目录未加载）");
        Check(!s.SizeExact, "含未加载目录时大小不精确");
        t.InfoFiles = 10;
        t.InfoSize = 999;
        s = t.Selection();
        Eq(s.Size, 999L, "全选时用分享信息的总大小");
        Eq(s.Count, 10, "全选时用分享信息的文件数");
        t.InfoFiles = -1;
        t.InfoSize = -1;

        // 展开已全选的目录：子项随父目录选中
        var a = t.Find("/a")!;
        t.AddPage(a, new[] { SE("/a/x", false, 10), SE("/a/y", false, 20) }, "next1");
        Check(a.Children.All(c => c.Checked == true), "子项继承全选");
        Check(t.Root.Checked == true, "加载子项后根仍全选");
        // 取消其中一项：目录变为部分选中，后续页仍算选中，需要先取完剩下的页
        t.SetChecked(t.Find("/a/x")!, false);
        Check(a.Checked == null, "取消一项后目录部分选中");
        Check(t.Root.Checked == null, "根部分选中");
        s = t.Selection();
        Check(!s.All, "部分选中时不是 all");
        Eq(string.Join(",", s.Paths), "/a/y,/b.txt,/c.zip", "部分选中时的路径");
        Eq(s.NeedsRest.Count, 1, "部分选中的目录还有后续页");
        t.AddPage(a, new[] { SE("/a/z", false, 5) }, "");
        Check(t.Find("/a/z")!.Checked == true, "后续页按「其余选中」加入");
        s = t.Selection();
        Eq(s.NeedsRest.Count, 0, "取完后续页");
        Eq(string.Join(",", s.Paths), "/a/y,/a/z,/b.txt,/c.zip", "取完后续页后的路径");
        Eq(s.Size, 175L, "部分选中的大小");
        Check(s.SizeExact, "全是文件时大小精确");
        // 重新勾上：目录与根回到全选
        t.SetChecked(t.Find("/a/x")!, true);
        Check(a.Checked == true && t.Root.Checked == true, "重新勾上后全选");
        // 全不选
        t.SetAll(false);
        Check(t.Selection().Empty && t.All().All(n => n.Checked == false), "全不选");
        // 只选目录里的一项
        t.SetChecked(t.Find("/a/y")!, true);
        Check(a.Checked == null && t.Root.Checked == null, "只选子项时父级部分选中");
        s = t.Selection();
        Eq(string.Join(",", s.Paths), "/a/y", "只选子项的路径");
        Eq(s.NeedsRest.Count, 0, "未选的后续页不用加载");
        // 选中整个目录（大小未知、已加载完）：按子项累计
        t.SetChecked(a, true);
        s = t.Selection();
        Eq(string.Join(",", s.Paths), "/a", "目录整体转存只列目录");
        Eq(s.Dirs, 1, "目录数");
        Eq(s.Size, 35L, "目录大小按已加载子项累计");
        Check(s.SizeExact, "目录加载完时大小精确");
        // 同一路径不重复添加；父目录不是请求目录时挂到已加载的父目录
        t.AddPage(t.Root, new[] { SE("/b.txt", false, 100), SE("/a/w", false, 1) }, "");
        Eq(t.Root.Children.Count, 3, "重复条目不添加");
        Check(t.Find("/a/w")?.Parent == a, "按路径挂到父目录");
        // 子目录起始的分享（sub_path）
        var t2 = new ShareTree("/sub");
        t2.AddPage(t2.Root, new[] { SE("/sub/1.txt", false, 1) }, "");
        Eq(t2.Find("/sub/1.txt")?.Depth, 0, "子目录起始时第一层深度为 0");
        // 名称里的控制字符与双向文字控制符
        Eq(ShareText.Clean("ab\u202Ec\u0007d\n"), "abcd", "去掉控制字符");

        // ---------- 提取码（只用于显示） ----------
        Eq(ShareText.ExtractPassword("链接：https://pan.baidu.com/s/1abcDEF 提取码：8k2m 复制这段内容"), "8k2m", "提取码：xxxx");
        Eq(ShareText.ExtractPassword("https://pan.baidu.com/s/1abcDEF?pwd=x9y8 提取码：0000"), "x9y8", "地址参数优先");
        Eq(ShareText.ExtractPassword("https://www.alipan.com/s/7QwErTy9UiOp code: Ab12"), "Ab12", "英文 code");
        Eq(ShareText.ExtractPassword("https://pan.quark.cn/s/3f8e2a1b9c0d"), "", "没有提取码");
        Eq(ShareText.ExtractPassword("https://a.com/s/1 " + new string('x', 70) + " 提取码：abcd"), "", "60 个字符以外不算");
        Eq(ShareText.ExtractPassword("1: https://pan.baidu.com/s/1aaa 提取码 1111\n2: https://pan.baidu.com/s/1bbb 提取码 2222", "https://pan.baidu.com/s/1bbb"), "2222", "多个链接按地址定位");
        Eq(ShareText.ExtractPassword("pan.baidu.com/s/1abc 密码:q1w2"), "q1w2", "没写 https 的地址");

        // ---------- 错误码 → 状态 ----------
        Eq(ShareText.StateFor("share_password_required", false), ShareState.NeedPassword, "需要提取码");
        Eq(ShareText.StateFor("share_password_required", true), ShareState.WrongPassword, "提取码错误");
        Eq(ShareText.StateFor("share_unavailable", false), ShareState.Unavailable, "已失效");
        Eq(ShareText.StateFor("verification_required", false), ShareState.Verification, "人工验证");
        Eq(ShareText.StateFor("not_supported", false), ShareState.NoStorage, "没有登录存储");
        Eq(ShareText.StateFor("rate_limited", false), ShareState.RateLimited, "限流");
        Eq(ShareText.StateFor("auth_expired", false), ShareState.AuthExpired, "存储登录失效");
        Eq(ShareText.StateFor("", false, 404), ShareState.OldDaemon, "旧后台服务");
        Eq(ShareText.StateFor("internal", false, 500), ShareState.Failed, "其他错误");

        // ---------- 目标位置 ----------
        Eq(ShareText.DefaultTarget(new List<string>(), _ => ""), "", "没有可写存储");
        Eq(ShareText.DefaultTarget(new List<string> { "百度", "百度2" }, _ => ""), "/百度", "默认第一个存储根目录");
        Eq(ShareText.DefaultTarget(new List<string> { "百度" }, st => st == "百度" ? "/来自分享" : ""), "/百度/来自分享", "上次转存目录");
        Eq(ShareText.InsideStorage("/百度/来自分享/a"), "/来自分享/a", "存储内路径");
        Eq(ShareText.InsideStorage("/百度"), "/", "存储根");
        var cs = new List<string> { "百度" };
        Check(!ShareText.IsCross("/百度/x", "baidu", "baidu", cs), "同网盘不跨");
        Check(!ShareText.IsCross("/百度2/x", "baidu", "baidu", cs), "同网盘的其他存储不跨");
        Check(ShareText.IsCross("/阿里/x", "baidu", "aliyundrive", cs), "不同网盘跨");
        Check(ShareText.IsCross("/远程/x", "baidu", "", cs), "不知道驱动时按跨网盘");
    }

    private static void LoginKindTests()
    {
        var old = Json.O("auth", Json.O("modes", Json.A("web_qrcode", "cookie", "web"), "webview_modes", Json.A("web")));
        Eq(DriverForm.LoginKind(old, "web_qrcode"), "qr", "旧内核按名字推断：扫码");
        Eq(DriverForm.LoginKind(old, "web"), "web", "旧内核：内嵌登录页");
        Eq(DriverForm.LoginKind(old, "cookie"), "cookie", "旧内核：Cookie");
        Check(!DriverForm.SupportsLoginWithConfig(old), "旧内核不支持带配置登录");
        var neu = Json.O("auth", Json.O("modes", Json.A("a", "b", "c", "d"), "mode_field", "login_mode",
            "mode_actions", Json.O("a", "paste_token", "b", "authorize", "c", "none", "d", "qrcode")),
            "fields", Json.A(Json.O("key", "login_mode", "type", "select", "options", Json.A(Json.O("value", "a"), Json.O("value", "b"), Json.O("value", "c"), Json.O("value", "d")))));
        Eq(DriverForm.LoginKind(neu, "a"), "token", "mode_actions：粘贴令牌");
        Eq(DriverForm.LoginKind(neu, "b"), "auth", "mode_actions：授权");
        Eq(DriverForm.LoginKind(neu, "d"), "qr", "mode_actions：扫码");
        Eq(DriverForm.LoginKind(neu, "c"), "none", "mode_actions：不需要登录");
        Check(DriverForm.SupportsLoginWithConfig(neu), "新内核支持带配置登录");
        var v = new Dictionary<string, object?> { ["login_mode"] = "c" };
        Check(!DriverForm.NeedsInteractiveAuth(neu, v), "none 不需要交互登录");
        v["login_mode"] = "a";
        Check(DriverForm.NeedsInteractiveAuth(neu, v), "粘贴令牌需要交互登录");
    }

    private static void FormatTests()
    {
        Eq(Fmt.Bytes(0), "0 B", "0 字节");
        Eq(Fmt.Bytes(1536), "1.5 KB", "KB");
        Eq(Fmt.Bytes(10L * 1024 * 1024 * 1024), "10 GB", "GB");
        Eq(UPath.Join("/", "a"), "/a", "根目录拼接");
        Eq(UPath.Parent("/a/b/"), "/a", "上级目录");
        Eq(UPath.Base("/a/b"), "b", "名字");
        Eq(Fmt.Time("0001-01-01T00:00:00Z"), (DateTime?)null, "零值时间");
        Check(Fmt.Time("2026-12-04T10:00:00Z") != null, "RFC 3339");
    }
    private static void PlayTests()
    {
        Check(PlayLogic.IsMedia("a.MKV", false) && PlayLogic.IsMedia("b.flac", false), "音视频文件");
        Check(!PlayLogic.IsMedia("a.jpg", false) && !PlayLogic.IsMedia("v.mp4", true), "图片与目录不是音视频");
        Eq(PlayLogic.TierOf("a.mp4"), PlayTier.Yes, "mp4 能直接播");
        Eq(PlayLogic.TierOf("a.mkv"), PlayTier.Maybe, "mkv 不一定能播");
        Eq(PlayLogic.TierOf("a.rmvb"), PlayTier.No, "rmvb 不能直接播");

        var r = Json.O("name", "a.mkv", "default", "480", "transcoding", false,
            "original", Json.O("url", "http://127.0.0.1:5/play/t0/a.mkv", "path", "/play/t0/a.mkv"),
            "streams", Json.A(
                Json.O("id", "1080", "label", "1080P", "url", "http://127.0.0.1:5/play/t1/index.m3u8", "path", "/play/t1/index.m3u8"),
                Json.O("id", "480", "label", "480P", "url", "http://127.0.0.1:5/play/t2/index.m3u8", "path", "/play/t2/index.m3u8")));
        var local = PlayLogic.Parse(r, "a.mkv", null);
        Eq(local.Sources.Count, 3, "原画加两档");
        Eq(local.Original?.Url, "http://127.0.0.1:5/play/t0/a.mkv", "本机用 url");
        Eq(PlayLogic.Choose(local, true), "480", "mkv 有转码流时用默认档");
        Eq(PlayLogic.Choose(local, false), PlayLogic.OriginalId, "不能播 HLS 时 mkv 退回原画");
        var remote = PlayLogic.Parse(r, "a.mkv", "https://nas.example.com/");
        Eq(remote.Original?.Url, "https://nas.example.com/play/t0/a.mkv", "远程服务器用 path 拼服务器地址");
        Eq(remote.Streams.First().Url, "https://nas.example.com/play/t1/index.m3u8", "转码流同样拼");

        var mp4 = PlayLogic.Parse(Json.O("original", Json.O("url", "http://h/play/t/a.mp4", "path", "/play/t/a.mp4"),
            "streams", Json.A(Json.O("id", "720", "label", "720P", "url", "http://h/play/x/index.m3u8"))), "a.mp4", null);
        Eq(PlayLogic.Choose(mp4, true), PlayLogic.OriginalId, "mp4 默认原画");
        Eq(mp4.DefaultStream, "720", "没有 default 时取第一档");

        var rm = PlayLogic.Parse(Json.O("original", Json.O("path", "/play/t/a.rmvb"), "streams", Json.A(), "transcoding", true), "a.rmvb", null);
        Eq(rm.Sources.Count, 0, "没有播放端口时本机没有地址");
        Eq(PlayLogic.Choose(rm, true), (string?)null, "都没有时不能播");
        Check(rm.Transcoding, "正在转码");
        var rm2 = PlayLogic.Parse(Json.O("original", Json.O("url", "http://h/play/t/a.rmvb"), "streams", Json.A(Json.O("id", "x", "url", "http://h/s"))), "a.rmvb", null);
        Eq(PlayLogic.Choose(rm2, true), "x", "原文件不能播时用转码流");
        Eq(PlayLogic.Choose(rm2, false), (string?)null, "转码流也播不了");
        Check(PlayLogic.Parse(Json.O(), "a.mp3", null).IsAudio, "音频");
    }

    private static void LinkTests()
    {
        // 菜单入口：按驱动声明的 links；远程服务器的存储按它的驱动；旧内核（没有 links 字段）只给分享
        var drivers = new List<JObj>
        {
            Json.O("id", "cos", "links", Json.A("public_link")),
            Json.O("id", "cos_account", "links", Json.A("public_link")),
            Json.O("id", "baidu", "links", Json.A("share")),
            Json.O("id", "lemuni", "links", Json.A("share")),
            Json.O("id", "local"),
        };
        LinkCaps.StorageDrivers.Clear();
        LinkCaps.Note("/", new List<JObj>
        {
            Json.O("name", "Cos", "path", "/Cos", "kind", "storage", "driver", "cos"),
            Json.O("name", "Tc", "kind", "storage", "driver", "cos_account"),
            Json.O("name", "Disk", "path", "/Disk", "kind", "storage", "driver", "local"),
            Json.O("name", "Home", "path", "/Home", "kind", "remote", "driver", "lemuni"),
            Json.O("name", "readme.md", "path", "/readme.md"),
        });
        LinkCaps.Note("/Home", new List<JObj> { Json.O("name", "Pan", "kind", "storage", "driver", "baidu"), Json.O("name", "Oss", "path", "/Home/Oss", "kind", "storage", "driver", "cos") });
        Eq(LinkCaps.For("/Cos/a/b.txt", drivers), (false, true), "对象存储：访问链接");
        Eq(LinkCaps.For("/Cos", drivers), (false, true), "存储根目录本身");
        Eq(LinkCaps.For("/Cosmos/a.txt", drivers), (false, false), "前缀不能只按字符串匹配");
        Eq(LinkCaps.For("/Tc/bucket/a.txt", drivers), (false, true), "账号型存储（条目没有 path 时按目录拼）");
        Eq(LinkCaps.For("/Disk/a.txt", drivers), (false, false), "local 都没有");
        Eq(LinkCaps.For("/Home/Pan/a.mp4", drivers), (true, false), "远程服务器的网盘按它的驱动：分享");
        Eq(LinkCaps.For("/Home/Oss/a.png", drivers), (false, true), "远程服务器的对象存储：访问链接");
        Eq(LinkCaps.For("/Home/Unknown/a.png", drivers), (false, false), "远程服务器上没见过的存储：都不给");
        var old = new List<JObj> { Json.O("id", "cos"), Json.O("id", "baidu") };
        Eq(LinkCaps.For("/Cos/a.txt", old), (true, false), "旧内核：只有分享（原来的行为）");
        Eq(LinkCaps.For("/Disk/a.txt", old), (true, false), "旧内核：分享总显示");
        Check(LinkCaps.AnyShareStorage(new List<JObj> { Json.O("kind", "storage", "driver", "baidu", "status", "ok") }, drivers), "有网盘存储时显示「我的分享」");
        Check(!LinkCaps.AnyShareStorage(new List<JObj> { Json.O("kind", "storage", "driver", "baidu", "status", "disabled"), Json.O("kind", "storage", "driver", "cos") }, drivers), "停用的网盘、对象存储不算");
        Check(!LinkCaps.AnyShareStorage(new List<JObj> { Json.O("kind", "remote", "driver", "lemuni") }, drivers), "远程服务器不进 GET /shares，不算");
        Check(!LinkCaps.AnyShareStorage(new List<JObj> { Json.O("kind", "storage", "driver", "baidu") }, old), "旧内核不显示");
        LinkCaps.StorageDrivers.Clear();

        // 有效期档位、自定义、上限
        Eq(LinkLogic.AllowedPresets(0).Count, 9, "不限时全部档位");
        Eq(string.Join(",", LinkLogic.AllowedPresets(604800)), "600,1800,3600,7200,43200,86400,604800", "S3 最长 7 天");
        Check(LinkLogic.Presets.All(s => LinkLogic.PresetKey(s).Length > 0), "每个档位都有文案");
        Eq(LinkLogic.CustomSeconds("40", "m"), 2400L, "自定义 40 分钟");
        Eq(LinkLogic.CustomSeconds(" 3 ", "d"), 259200L, "自定义 3 天");
        Eq(LinkLogic.CustomSeconds("0", "h"), 0L, "0 不行");
        Eq(LinkLogic.CustomSeconds("-2", "h"), 0L, "负数不行");
        Eq(LinkLogic.CustomSeconds("1.5", "h"), 0L, "小数不行");
        Eq(LinkLogic.CustomSeconds("99999999999999999", "d"), 0L, "太大不行");
        Eq(LinkLogic.Validate(8 * 86400, 604800), "too_long", "超上限");
        Eq(LinkLogic.Validate(7 * 86400, 604800), (string?)null, "等于上限可以");
        Eq(LinkLogic.Validate(400 * 86400, 0), (string?)null, "不限");
        Eq(LinkLogic.Validate(0, 0), "invalid", "0 秒");
        Eq(LinkLogic.Human(604800), (7L, "d"), "7 天");
        Eq(LinkLogic.Human(43200), (12L, "h"), "12 小时");
        Eq(LinkLogic.Human(5400), (90L, "m"), "90 分钟");

        // 记住上次选择
        var c = LinkLogic.Initial("", 0);
        Check(!c.Custom && c.Preset == 3600, "默认 1 小时");
        Eq(LinkLogic.Initial("86400", 0).Preset, 86400L, "记住的档位");
        Eq(LinkLogic.Initial("31536000", 604800).Preset, 3600L, "记住的档位超上限时回到 1 小时");
        Eq(LinkLogic.Initial("3600", 1800).Preset, 1800L, "1 小时也超限时取允许的最长档位");
        var cc = LinkLogic.Initial("c:40:m", 0);
        Check(cc.Custom && cc.Number == "40" && cc.Unit == "m" && cc.Seconds == 2400, "记住的自定义");
        Eq(new LinkLogic.Choice(0, "2", "h").ToString(), "c:2:h", "自定义写回偏好");
        Eq(LinkLogic.Choice.Parse("garbage").Preset, 3600L, "坏值按 1 小时");
        Eq(LinkLogic.Choice.Parse("c:5:x").Unit, "m", "坏单位按分钟");

        // 默认链接类型与默认域名
        Check(!LinkLogic.DefaultSigned(true, true), "公共读：不带签名");
        Check(LinkLogic.DefaultSigned(false, true), "私有读：带签名");
        Check(LinkLogic.DefaultSigned(null, true), "未知：带签名");
        Check(!LinkLogic.DefaultSigned(false, false), "默认域名不能签名：只能不带签名");
        Eq(LinkLogic.PublicOf(Json.O("public", null)), (bool?)null, "public 为 null");
        Eq(LinkLogic.PublicOf(Json.O("public", false)), (bool?)false, "public 为 false");
        var info = Json.O("domains", Json.A(Json.O("host", "a", "kind", "default"), Json.O("host", "b", "kind", "cdn", "default", true)));
        Eq(LinkLogic.DefaultDomain(info)?.Str("host"), "b", "default 标记的域名");
        Eq(LinkLogic.DefaultDomain(Json.O("domains", Json.A(Json.O("host", "a"))))?.Str("host"), "a", "没有标记时第一个");
        Eq(LinkLogic.DefaultDomain(new JObj()), (JObj?)null, "没有域名");
        Check(new[] { "default", "accelerate", "custom_origin", "website", "cdn", "manual" }.All(k => LinkLogic.KindKey(k).Length > 0), "六种域名类别都有文案");

        // 导出
        var h = new Dictionary<string, string>(StringComparer.OrdinalIgnoreCase) { ["x-lemuni-truncated"] = "true", ["X-Lemuni-Count"] = "100000" };
        Eq(LinkLogic.ExportHeaders(k => h.TryGetValue(k, out var v) ? v : ""), (true, 100000L), "截断与数量");
        Eq(LinkLogic.ExportHeaders(_ => ""), (false, -1L), "没有响应头");
        Eq(LinkLogic.ExportFileName("/Cos/bucket/安装包", "csv"), "安装包-links.csv", "导出文件名");
        Eq(LinkLogic.ExportFileName("/Cos/a:b", "txt"), "a_b-links.txt", "文件名里的非法字符");

        // 我的分享
        var one = Json.O("id", "1", "url", "https://pan.example.com/s/1", "password", "8k2m", "paths", Json.A("/Pan/docs/a.pdf"), "expires", "0001-01-01T00:00:00Z", "created", "2026-12-10T00:00:00Z");
        var many = Json.O("id", "2", "url", "https://pan.example.com/s/2", "paths", Json.A("/Pan/x", "/Pan/y"), "expires", "2027-01-01T00:00:00Z", "created", "2026-12-12T00:00:00Z");
        Eq(MyShares.Name(one), "a.pdf", "单项名称");
        Eq(MyShares.Name(many), "myshares.name_more", "多项「等 N 项」");
        Check(MyShares.Permanent(one), "零值时间是永久有效");
        Check(MyShares.Permanent(Json.O("id", "3")), "没有过期时间是永久有效");
        Check(!MyShares.Permanent(many), "有过期时间");
        Eq(MyShares.CopyText(one), "myshares.copy_text_pw", "带提取码的复制文字");
        Eq(MyShares.CopyText(many), "myshares.copy_text", "没有提取码");
        Eq(string.Join(",", MyShares.Sorted(new[] { one, many, Json.O("id", "4", "paths", Json.A("/P/z")) }).Select(x => x.Str("id"))), "2,1,4", "按创建时间倒序");
    }
}

