using System.Globalization;
using System.IO;
using System.Text;

namespace LemuniDrive;

/// <summary>接口错误（spec §15）：{"error": {"code", "message", "detail"}}。message 已是给人看的话，界面直接显示。</summary>
internal sealed class ApiError : Exception
{
    public int Status { get; }
    public string Code { get; }
    public JObj Detail { get; }
    private readonly string text;

    public ApiError(int status, string code, string message, JObj? detail = null) : base(message)
    {
        Status = status;
        Code = code;
        text = message;
        Detail = detail ?? new JObj();
    }

    public override string Message
    {
        get
        {
            if (text.Length > 0) return text;
            return Code switch
            {
                "reauth_required" => L.IsZh ? "需要重新验证身份" : "Please verify your identity again",
                "not_found" => L.IsZh ? "不存在" : "Not found",
                "forbidden" => L.IsZh ? "没有权限" : "Permission denied",
                _ => Code.Length == 0 ? "HTTP " + Status : Code,
            };
        }
    }
}

/// <summary>进度：(已完成字节, 总字节；未知为 -1)</summary>
internal delegate void ProgressHandler(long done, long total);

/// <summary>
/// 守护进程接口客户端（spec §15）。前缀默认 /api/v1；「管理服务器」模式用 Proxied(id) 得到经 /remotes/{id}/proxy 转发的客户端（spec §11）。
/// 全部调用异步；超时：普通请求 30 秒、列目录 60 秒（docs/desktop.md §4.1）。
/// </summary>
internal sealed class Api
{
    public static readonly Api Local = new("/api/v1");

    public readonly string Prefix;

    public Api(string prefix) { Prefix = prefix; }

    public Api Proxied(long remoteId) => new($"/api/v1/remotes/{remoteId}/proxy");

    /// <summary>查询串编码：只保留非保留字符与「/」（路径参数读起来清楚），其余百分号编码</summary>
    public static string Encode(string s)
    {
        var sb = new StringBuilder(s.Length + 8);
        foreach (var b in Encoding.UTF8.GetBytes(s))
        {
            var c = (char)b;
            if (c is >= 'a' and <= 'z' or >= 'A' and <= 'Z' or >= '0' and <= '9' or '-' or '.' or '_' or '~' or '/') sb.Append(c);
            else sb.Append('%').Append(b.ToString("X2", CultureInfo.InvariantCulture));
        }
        return sb.ToString();
    }

    public static Dictionary<string, string?> Q(params string?[] kv)
    {
        var d = new Dictionary<string, string?>(StringComparer.Ordinal);
        for (var i = 0; i + 1 < kv.Length; i += 2) d[kv[i]!] = kv[i + 1];
        return d;
    }

    public string Target(string path, IDictionary<string, string?>? query = null)
    {
        var t = Prefix + path;
        if (query == null) return t;
        var parts = query.Where(kv => kv.Value != null).OrderBy(kv => kv.Key, StringComparer.Ordinal).Select(kv => Encode(kv.Key) + "=" + Encode(kv.Value!)).ToList();
        return parts.Count == 0 ? t : t + "?" + string.Join("&", parts);
    }

    // ---------- 通用调用 ----------

    public async Task<object?> Call(string method, string path, IDictionary<string, string?>? query = null, object? body = null,
        int timeoutMs = 30000, CancellationToken ct = default, IEnumerable<KeyValuePair<string, string>>? headers = null)
    {
        HttpBody? b = body != null ? HttpBody.Json(body) : method is "POST" or "PUT" or "PATCH" ? HttpBody.Json(new JObj()) : null;
        using var resp = await PipeHttp.SendAsync(method, Target(path, query), headers, b, timeoutMs, ct).ConfigureAwait(false);
        var data = await resp.Body.ReadAllWithTimeout(resp, timeoutMs, ct).ConfigureAwait(false);
        return Decode(resp.Head, data);
    }

    public static object? Decode(HttpHead head, byte[] data)
    {
        var text = Encoding.UTF8.GetString(data);
        object? j = null;
        if (text.Trim().Length > 0) Json.TryParse(text, out j);
        if (head.Ok) return j;
        var e = (j as JObj)?.Obj("error");
        if (e == null) throw new ApiError(head.Status, "", text.Length > 300 ? text.Substring(0, 300) : text);
        throw new ApiError(head.Status, e.Str("code"), e.Str("message"), e.Obj("detail"));
    }

    public async Task<JObj> Obj(string method, string path, IDictionary<string, string?>? query = null, object? body = null, int timeoutMs = 30000, CancellationToken ct = default)
        => await Call(method, path, query, body, timeoutMs, ct).ConfigureAwait(false) as JObj ?? new JObj();

    public Task<JObj> Get(string path, IDictionary<string, string?>? query = null, int timeoutMs = 30000, CancellationToken ct = default) => Obj("GET", path, query, null, timeoutMs, ct);
    public Task<JObj> Post(string path, object? body = null, IDictionary<string, string?>? query = null, int timeoutMs = 30000) => Obj("POST", path, query, body ?? new JObj(), timeoutMs);
    public Task<JObj> Patch(string path, object body) => Obj("PATCH", path, null, body);
    public Task<JObj> Put(string path, object body) => Obj("PUT", path, null, body);
    public Task<JObj> Delete(string path, IDictionary<string, string?>? query = null) => Obj("DELETE", path, query);

    /// <summary>列表接口的 items</summary>
    public async Task<List<JObj>> Items(string path, IDictionary<string, string?>? query = null, int timeoutMs = 30000)
        => (await Get(path, query, timeoutMs).ConfigureAwait(false)).ArrOrEmpty("items").Objs().ToList();

    // ---------- 文件内容 ----------

    /// <summary>上传本机文件到统一路径（PUT /fs/content，流式发送）。conflict：error / overwrite / skip / rename</summary>
    public async Task<JObj> Upload(string file, string path, string conflict = "error", DateTime? modTime = null, ProgressHandler? progress = null, CancellationToken ct = default)
    {
        var q = Q("path", path, "conflict", conflict, "mod_time", modTime.HasValue ? Fmt.Rfc3339(modTime.Value) : null);
        var size = new FileInfo(file).Length;
        using var resp = await PipeHttp.SendAsync("PUT", Target("/fs/content", q), null, HttpBody.FromFile(file), 600000, ct, n => progress?.Invoke(n, size)).ConfigureAwait(false);
        var data = await resp.ReadAllAsync(ct).ConfigureAwait(false);
        return Decode(resp.Head, data) as JObj ?? new JObj();
    }

    /// <summary>断点续传上传（POST /uploads → PUT /uploads/{id}?offset= 分段 → complete），大文件用</summary>
    public async Task<JObj> ResumableUpload(string file, string path, string conflict = "error", DateTime? modTime = null, ProgressHandler? progress = null, CancellationToken ct = default)
    {
        var size = new FileInfo(file).Length;
        var body = Json.O("path", path, "size", size, "conflict", conflict);
        if (modTime.HasValue) body["mod_time"] = Fmt.Rfc3339(modTime.Value);
        var s = await Post("/uploads", body).ConfigureAwait(false);
        var id = s.Str("id");
        var offset = s.Long("offset");
        var part = s.Long("part_size") > 0 ? s.Long("part_size") : 16L * 1024 * 1024;
        try
        {
            while (offset < size)
            {
                ct.ThrowIfCancellationRequested();
                var len = Math.Min(part, size - offset);
                var start = offset;
                using var resp = await PipeHttp.SendAsync("PUT", Target("/uploads/" + Encode(id), Q("offset", offset.ToString(CultureInfo.InvariantCulture))), null,
                    HttpBody.FromFile(file, offset, len), 300000, ct, n => progress?.Invoke(start + n, size)).ConfigureAwait(false);
                var data = await resp.ReadAllAsync(ct).ConfigureAwait(false);
                if (!resp.Head.Ok)
                {
                    // 偏移不符时按服务端已接收的字节数继续（spec §15.1 /uploads/{id}，detail.offset）
                    Json.TryParse(Encoding.UTF8.GetString(data), out var ej);
                    var detail = (ej as JObj)?.Obj("error")?.Obj("detail");
                    if (detail != null && detail.Has("offset") && detail.Long("offset") != start)
                    {
                        offset = detail.Long("offset");
                        continue;
                    }
                    Decode(resp.Head, data);
                }
                Json.TryParse(Encoding.UTF8.GetString(data), out var rj);
                offset = rj is JObj r && r.Has("offset") ? r.Long("offset") : offset + len;
            }
            return await Post("/uploads/" + Encode(id) + "/complete", null, null, 600000).ConfigureAwait(false);
        }
        catch (OperationCanceledException)
        {
            try { await Delete("/uploads/" + Encode(id)).ConfigureAwait(false); }
            catch { }
            throw;
        }
    }

    /// <summary>下载统一路径的文件到本机文件（流式写入，失败时删除半截文件）</summary>
    public async Task Download(string path, string file, ProgressHandler? progress = null, CancellationToken ct = default)
    {
        using var resp = await PipeHttp.SendAsync("GET", Target("/fs/content", Q("path", path)), new[] { new KeyValuePair<string, string>("Accept", "*/*") }, null, 120000, ct).ConfigureAwait(false);
        if (!resp.Head.Ok)
        {
            Decode(resp.Head, await resp.ReadAllAsync(ct).ConfigureAwait(false));
            return;
        }
        var total = resp.Head.ContentLength;
        try
        {
            using var fs = new FileStream(file, FileMode.Create, FileAccess.Write, FileShare.None, 1 << 16, FileOptions.Asynchronous);
            var buf = new byte[256 * 1024];
            long done = 0;
            while (true)
            {
                var n = await resp.Body.ReadAsync(buf, 0, buf.Length, ct).ConfigureAwait(false);
                if (n <= 0) break;
                await fs.WriteAsync(buf, 0, n, ct).ConfigureAwait(false);
                done += n;
                progress?.Invoke(done, total);
            }
        }
        catch
        {
            try { File.Delete(file); }
            catch { }
            throw;
        }
    }

    /// <summary>
    /// 缩略图（GET /fs/thumb，docs/spec.md §15.6）：size 为 small（长边 320）或 large（长边 1280），返回 JPEG / PNG。
    /// 没有缩略图时抛 ApiError（404 not_supported；旧内核没有这个接口时为 404 not_found）。
    /// </summary>
    public async Task<byte[]> Thumb(string path, string size, CancellationToken ct = default)
    {
        using var resp = await PipeHttp.SendAsync("GET", Target("/fs/thumb", Q("path", path, "size", size)), new[] { new KeyValuePair<string, string>("Accept", "*/*") }, null, 60000, ct).ConfigureAwait(false);
        var data = await resp.ReadAllAsync(ct).ConfigureAwait(false);
        if (!resp.Head.Ok)
        {
            Decode(resp.Head, data);
            return Array.Empty<byte>();
        }
        return data;
    }

    /// <summary>读文件开头（文本预览）</summary>
    public async Task<byte[]> ReadPrefix(string path, int maxBytes, CancellationToken ct = default)
    {
        var headers = new[] { new KeyValuePair<string, string>("Range", "bytes=0-" + (maxBytes - 1).ToString(CultureInfo.InvariantCulture)), new KeyValuePair<string, string>("Accept", "*/*") };
        using var resp = await PipeHttp.SendAsync("GET", Target("/fs/content", Q("path", path)), headers, null, 60000, ct).ConfigureAwait(false);
        if (!resp.Head.Ok)
        {
            Decode(resp.Head, await resp.ReadAllAsync(ct).ConfigureAwait(false));
            return Array.Empty<byte>();
        }
        using var ms = new MemoryStream();
        var buf = new byte[64 * 1024];
        while (ms.Length < maxBytes)
        {
            var n = await resp.Body.ReadAsync(buf, 0, (int)Math.Min(buf.Length, maxBytes - ms.Length), ct).ConfigureAwait(false);
            if (n <= 0) break;
            ms.Write(buf, 0, n);
        }
        return ms.ToArray();
    }
}

internal static class StreamTimeouts
{
    /// <summary>在 timeoutMs 内读完响应体（普通 JSON 接口）</summary>
    public static async Task<byte[]> ReadAllWithTimeout(this Stream _, HttpResponse resp, int timeoutMs, CancellationToken ct)
    {
        using var cts = CancellationTokenSource.CreateLinkedTokenSource(ct);
        cts.CancelAfter(timeoutMs);
        using var reg = cts.Token.Register(resp.Dispose);
        try { return await resp.ReadAllAsync(cts.Token).ConfigureAwait(false); }
        catch (Exception) when (cts.IsCancellationRequested && !ct.IsCancellationRequested) { throw new TimeoutException("读取后台服务响应超时"); }
    }
}
