using System.ComponentModel;
using System.Globalization;
using System.IO;
using System.IO.Pipes;
using System.Runtime.InteropServices;
using System.Security.Principal;
using System.Text;
using Microsoft.Win32.SafeHandles;

namespace LemuniDrive;

/// <summary>守护进程没有运行（命名管道不存在）</summary>
internal sealed class NotRunningException : Exception
{
    public NotRunningException(string message) : base(message) { }
}

/// <summary>本机控制通道的通信错误（连接、协议、超时）</summary>
internal sealed class ChannelException : Exception
{
    public ChannelException(string message, Exception? inner = null) : base(message, inner) { }
}

/// <summary>响应头</summary>
internal sealed class HttpHead
{
    public int Status;
    public readonly Dictionary<string, string> Headers = new(StringComparer.OrdinalIgnoreCase);
    public string Header(string name) => Headers.TryGetValue(name, out var v) ? v : "";
    public long ContentLength => long.TryParse(Header("Content-Length"), NumberStyles.Integer, CultureInfo.InvariantCulture, out var n) ? n : -1;
    public bool Ok => Status is >= 200 and < 300;
}

/// <summary>请求体：内存数据，或文件的一段（流式发送，不整块读进内存）</summary>
internal sealed class HttpBody
{
    public byte[]? Bytes;
    public string? File;
    public long Offset;
    /// <summary>文件段长度；-1 表示到文件末尾</summary>
    public long Length = -1;
    public string ContentType = "application/json";

    public static HttpBody Json(object? v) => new() { Bytes = new UTF8Encoding(false).GetBytes(LemuniDrive.Json.Stringify(v)) };
    public static HttpBody FromFile(string path, long offset = 0, long length = -1) => new() { File = path, Offset = offset, Length = length, ContentType = "application/octet-stream" };

    public long Size
    {
        get
        {
            if (Bytes != null) return Bytes.Length;
            if (File == null) return 0;
            var total = new FileInfo(File).Length;
            return Length >= 0 ? Math.Min(Length, Math.Max(0, total - Offset)) : Math.Max(0, total - Offset);
        }
    }
}

/// <summary>一次请求的响应：响应头 + 响应体流。Dispose 关闭连接。</summary>
internal sealed class HttpResponse : IDisposable
{
    public readonly HttpHead Head;
    public readonly Stream Body;
    private readonly IDisposable conn;

    public HttpResponse(HttpHead head, Stream body, IDisposable conn)
    {
        Head = head;
        Body = body;
        this.conn = conn;
    }

    public async Task<byte[]> ReadAllAsync(CancellationToken ct, long max = 64L * 1024 * 1024)
    {
        using var ms = new MemoryStream();
        var buf = new byte[64 * 1024];
        while (true)
        {
            var n = await Body.ReadAsync(buf, 0, buf.Length, ct).ConfigureAwait(false);
            if (n <= 0) break;
            ms.Write(buf, 0, n);
            if (ms.Length > max) throw new ChannelException("响应过大");
        }
        return ms.ToArray();
    }

    public void Dispose()
    {
        try { conn.Dispose(); }
        catch { }
    }
}

/// <summary>
/// 命名管道上的 HTTP/1.1（docs/desktop.md §4.1）：每个请求一条连接（Connection: close），JSON 正文；响应体支持
/// Content-Length、chunked 与读到连接关闭三种形式。连接后核对管道服务端进程属于当前用户（防止连到别人伪造的管道）。
/// </summary>
internal static class PipeHttp
{
    public const string Host = "lemuni-drive.local";

    /// <summary>管道名（不含 \\.\pipe\ 前缀）</summary>
    public static string PipeName = "";

    /// <summary>
    /// 数据目录对应的管道名（与内核 internal/localctl/localctl_windows.go 的 address 一致）：默认数据目录为 lemuni-drive-&lt;SID&gt;；
    /// 其他数据目录在后面加 -&lt;小写清理后路径的 SHA-256 前 4 字节十六进制&gt;。
    /// </summary>
    public static string PipeNameFor(string dataDir)
    {
        var sid = WindowsIdentity.GetCurrent().User?.Value ?? "";
        var name = "lemuni-drive-" + sid;
        var def = CleanPath(Paths.DefaultDataDir);
        var dir = CleanPath(dataDir);
        if (!string.Equals(def, dir, StringComparison.OrdinalIgnoreCase))
        {
            using var sha = System.Security.Cryptography.SHA256.Create();
            var sum = sha.ComputeHash(Encoding.UTF8.GetBytes(dir.ToLowerInvariant()));
            name += "-" + BitConverter.ToString(sum, 0, 4).Replace("-", "").ToLowerInvariant();
        }
        return name;
    }

    /// <summary>近似 Go 的 filepath.Clean（Windows）：绝对路径、反斜杠、去掉末尾分隔符（盘符根目录保留）</summary>
    public static string CleanPath(string p)
    {
        try { p = IOPath.GetFullPath(p); }
        catch { }
        p = p.Replace('/', '\\');
        while (p.Length > 3 && p.EndsWith("\\", StringComparison.Ordinal)) p = p.Substring(0, p.Length - 1);
        return p;
    }

    /// <summary>管道是否存在（不建立连接）</summary>
    public static bool Exists()
    {
        if (WaitNamedPipe(@"\\.\pipe\" + PipeName, 1)) return true;
        var err = Marshal.GetLastWin32Error();
        // ERROR_SEM_TIMEOUT(121)：管道存在但所有实例都忙
        return err == 121;
    }

    private static async Task<NamedPipeClientStream> ConnectAsync(int timeoutMs, CancellationToken ct)
    {
        if (string.IsNullOrEmpty(PipeName)) throw new NotRunningException("未设置本机控制通道");
        if (!Exists()) throw new NotRunningException(L.T("boot.stopped"));
        var pipe = new NamedPipeClientStream(".", PipeName, PipeDirection.InOut, PipeOptions.Asynchronous);
        try
        {
            await pipe.ConnectAsync(Math.Max(500, Math.Min(timeoutMs, 10000)), ct).ConfigureAwait(false);
        }
        catch (TimeoutException e)
        {
            pipe.Dispose();
            if (!Exists()) throw new NotRunningException(L.T("boot.stopped"));
            throw new ChannelException("连接本机控制通道超时", e);
        }
        catch
        {
            pipe.Dispose();
            throw;
        }
        try { VerifyServer(pipe.SafePipeHandle); }
        catch
        {
            pipe.Dispose();
            throw;
        }
        return pipe;
    }

    /// <summary>核对管道服务端进程的用户 SID 等于当前用户</summary>
    private static void VerifyServer(SafePipeHandle h)
    {
        if (!GetNamedPipeServerProcessId(h, out var pid)) throw new ChannelException("读取本机控制通道对端进程失败", new Win32Exception(Marshal.GetLastWin32Error()));
        var proc = OpenProcess(0x1000 /* PROCESS_QUERY_LIMITED_INFORMATION */, false, pid);
        if (proc == IntPtr.Zero) throw new ChannelException("打开本机控制通道对端进程失败", new Win32Exception(Marshal.GetLastWin32Error()));
        try
        {
            if (!OpenProcessToken(proc, 0x0008 /* TOKEN_QUERY */, out var tok)) throw new ChannelException("读取本机控制通道对端令牌失败", new Win32Exception(Marshal.GetLastWin32Error()));
            try
            {
                using var id = new WindowsIdentity(tok);
                var me = WindowsIdentity.GetCurrent().User;
                if (id.User == null || me == null || !id.User.Equals(me)) throw new ChannelException("本机控制通道对端身份核对失败");
            }
            finally { CloseHandle(tok); }
        }
        finally { CloseHandle(proc); }
    }

    /// <summary>
    /// 发送一个请求并读出响应头；响应体由调用方从 HttpResponse.Body 读。timeoutMs 是连接与等到响应头的时间（之后的读取由 ct 控制）。
    /// sent：请求体已发送的字节数（上传进度）。
    /// </summary>
    public static async Task<HttpResponse> SendAsync(string method, string target, IEnumerable<KeyValuePair<string, string>>? headers, HttpBody? body,
        int timeoutMs, CancellationToken ct, Action<long>? sent = null)
    {
        using var headCts = CancellationTokenSource.CreateLinkedTokenSource(ct);
        headCts.CancelAfter(timeoutMs);
        NamedPipeClientStream pipe;
        try { pipe = await ConnectAsync(timeoutMs, headCts.Token).ConfigureAwait(false); }
        catch (OperationCanceledException) when (!ct.IsCancellationRequested) { throw new TimeoutException("连接后台服务超时"); }
        // 取消时关闭管道，让挂起的读写立即返回
        var reg = ct.Register(() => { try { pipe.Dispose(); } catch { } });
        try
        {
            var sb = new StringBuilder();
            sb.Append(method).Append(' ').Append(target).Append(" HTTP/1.1\r\n");
            sb.Append("Host: ").Append(Host).Append("\r\n");
            sb.Append("Connection: close\r\n");
            var hasAccept = false;
            var hasType = false;
            if (headers != null)
                foreach (var kv in headers)
                {
                    if (kv.Key.IndexOfAny(new[] { '\r', '\n', ':' }) >= 0 || kv.Value.IndexOfAny(new[] { '\r', '\n' }) >= 0) throw new ArgumentException("请求头不合法");
                    if (kv.Key.Equals("Accept", StringComparison.OrdinalIgnoreCase)) hasAccept = true;
                    if (kv.Key.Equals("Content-Type", StringComparison.OrdinalIgnoreCase)) hasType = true;
                    sb.Append(kv.Key).Append(": ").Append(kv.Value).Append("\r\n");
                }
            if (!hasAccept) sb.Append("Accept: application/json\r\n");
            sb.Append("User-Agent: LemuniDrive-Windows/").Append(AppInfo.Version).Append("\r\n");
            // 本客户端能显示内嵌官方登录页（docs/drivers.md §3.1）；经 /remotes/{id}/proxy 时守护进程原样转发给服务器
            sb.Append("X-Lemuni-Client-Caps: webview\r\n");
            long size = body?.Size ?? 0;
            if (body != null)
            {
                if (!hasType) sb.Append("Content-Type: ").Append(body.ContentType).Append("\r\n");
                sb.Append("Content-Length: ").Append(size.ToString(CultureInfo.InvariantCulture)).Append("\r\n");
            }
            else if (method is "POST" or "PUT" or "PATCH") sb.Append("Content-Length: 0\r\n");
            sb.Append("\r\n");
            var headBytes = Encoding.UTF8.GetBytes(sb.ToString());
            await pipe.WriteAsync(headBytes, 0, headBytes.Length, ct).ConfigureAwait(false);
            if (body?.Bytes != null)
            {
                await pipe.WriteAsync(body.Bytes, 0, body.Bytes.Length, ct).ConfigureAwait(false);
                sent?.Invoke(body.Bytes.Length);
            }
            else if (body?.File != null)
            {
                using var fs = new FileStream(body.File, FileMode.Open, FileAccess.Read, FileShare.ReadWrite | FileShare.Delete, 1 << 16, FileOptions.Asynchronous | FileOptions.SequentialScan);
                fs.Seek(body.Offset, SeekOrigin.Begin);
                var buf = new byte[256 * 1024];
                long done = 0;
                while (done < size)
                {
                    var want = (int)Math.Min(buf.Length, size - done);
                    var n = await fs.ReadAsync(buf, 0, want, ct).ConfigureAwait(false);
                    if (n <= 0) throw new ChannelException("文件在上传过程中变短了");
                    await pipe.WriteAsync(buf, 0, n, ct).ConfigureAwait(false);
                    done += n;
                    sent?.Invoke(done);
                }
            }
            await pipe.FlushAsync(ct).ConfigureAwait(false);

            var reader = new BufferedPipeReader(pipe);
            HttpHead head;
            using (var waitCts = CancellationTokenSource.CreateLinkedTokenSource(ct))
            {
                // 上传完成后等待响应头的时间（大文件的服务端处理可能较久，按调用方给的超时）
                waitCts.CancelAfter(timeoutMs);
                using var reg2 = waitCts.Token.Register(() => { try { pipe.Dispose(); } catch { } });
                try { head = await ReadHeadAsync(reader, waitCts.Token).ConfigureAwait(false); }
                catch (Exception) when (waitCts.IsCancellationRequested && !ct.IsCancellationRequested) { throw new TimeoutException("等待后台服务响应超时"); }
            }
            Stream bodyStream;
            if (method == "HEAD" || head.Status is 204 or 304) bodyStream = new MemoryStream(Array.Empty<byte>());
            else if (head.Header("Transfer-Encoding").IndexOf("chunked", StringComparison.OrdinalIgnoreCase) >= 0) bodyStream = new ChunkedStream(reader);
            else if (head.ContentLength >= 0) bodyStream = new LengthStream(reader, head.ContentLength);
            else bodyStream = new LengthStream(reader, -1);
            return new HttpResponse(head, bodyStream, new Disposer(() => { reg.Dispose(); pipe.Dispose(); }));
        }
        catch (ObjectDisposedException) when (ct.IsCancellationRequested)
        {
            reg.Dispose();
            pipe.Dispose();
            throw new OperationCanceledException(ct);
        }
        catch (IOException e) when (ct.IsCancellationRequested)
        {
            reg.Dispose();
            pipe.Dispose();
            throw new OperationCanceledException(e.Message, ct);
        }
        catch (IOException e)
        {
            reg.Dispose();
            pipe.Dispose();
            throw new ChannelException("与后台服务的连接断开了：" + e.Message, e);
        }
        catch
        {
            reg.Dispose();
            pipe.Dispose();
            throw;
        }
    }

    internal static async Task<HttpHead> ReadHeadAsync(BufferedPipeReader r, CancellationToken ct)
    {
        var line = await r.ReadLineAsync(ct).ConfigureAwait(false) ?? throw new ChannelException("后台服务关闭了连接");
        // 1xx 临时响应（例如 100 Continue）跳过
        while (true)
        {
            var parts = line.Split(new[] { ' ' }, 3);
            if (parts.Length < 2 || !parts[0].StartsWith("HTTP/", StringComparison.Ordinal) || !int.TryParse(parts[1], out var status))
                throw new ChannelException("后台服务的响应格式不正确");
            var head = new HttpHead { Status = status };
            while (true)
            {
                var h = await r.ReadLineAsync(ct).ConfigureAwait(false) ?? throw new ChannelException("响应头不完整");
                if (h.Length == 0) break;
                var c = h.IndexOf(':');
                if (c <= 0) continue;
                var k = h.Substring(0, c).Trim();
                var v = h.Substring(c + 1).Trim();
                head.Headers[k] = head.Headers.TryGetValue(k, out var old) ? old + ", " + v : v;
            }
            if (status is >= 100 and < 200)
            {
                line = await r.ReadLineAsync(ct).ConfigureAwait(false) ?? throw new ChannelException("后台服务关闭了连接");
                continue;
            }
            return head;
        }
    }

    private sealed class Disposer : IDisposable
    {
        private Action? a;
        public Disposer(Action a) { this.a = a; }
        public void Dispose() { Interlocked.Exchange(ref a, null)?.Invoke(); }
    }

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern bool WaitNamedPipe(string name, int timeout);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool GetNamedPipeServerProcessId(SafePipeHandle pipe, out uint serverProcessId);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern IntPtr OpenProcess(uint access, bool inherit, uint pid);

    [DllImport("advapi32.dll", SetLastError = true)]
    private static extern bool OpenProcessToken(IntPtr process, uint access, out IntPtr token);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool CloseHandle(IntPtr h);
}

/// <summary>带缓冲的读取：先按行读响应头，再把剩余字节交给响应体流</summary>
internal sealed class BufferedPipeReader
{
    private readonly Stream s;
    private readonly byte[] buf = new byte[64 * 1024];
    private int pos, len;

    public BufferedPipeReader(Stream s) { this.s = s; }

    private async Task<bool> FillAsync(CancellationToken ct)
    {
        if (pos < len) return true;
        pos = 0;
        len = await s.ReadAsync(buf, 0, buf.Length, ct).ConfigureAwait(false);
        return len > 0;
    }

    /// <summary>读一行（去掉 \r\n）；连接已关闭且没有数据时返回 null。行长上限 64 KiB。</summary>
    public async Task<string?> ReadLineAsync(CancellationToken ct)
    {
        var line = new List<byte>(128);
        while (true)
        {
            if (!await FillAsync(ct).ConfigureAwait(false)) return line.Count == 0 ? null : Encoding.UTF8.GetString(line.ToArray());
            while (pos < len)
            {
                var b = buf[pos++];
                if (b == (byte)'\n')
                {
                    if (line.Count > 0 && line[line.Count - 1] == (byte)'\r') line.RemoveAt(line.Count - 1);
                    return Encoding.UTF8.GetString(line.ToArray());
                }
                line.Add(b);
                if (line.Count > 64 * 1024) throw new ChannelException("响应行过长");
            }
        }
    }

    /// <summary>读最多 count 字节；连接关闭返回 0</summary>
    public async Task<int> ReadAsync(byte[] dst, int offset, int count, CancellationToken ct)
    {
        if (count <= 0) return 0;
        if (!await FillAsync(ct).ConfigureAwait(false)) return 0;
        var n = Math.Min(count, len - pos);
        Buffer.BlockCopy(buf, pos, dst, offset, n);
        pos += n;
        return n;
    }
}

/// <summary>只读流的公共部分</summary>
internal abstract class ReadOnlyBodyStream : Stream
{
    public override bool CanRead => true;
    public override bool CanSeek => false;
    public override bool CanWrite => false;
    public override long Length => throw new NotSupportedException();
    public override long Position { get => throw new NotSupportedException(); set => throw new NotSupportedException(); }
    public override void Flush() { }
    public override long Seek(long offset, SeekOrigin origin) => throw new NotSupportedException();
    public override void SetLength(long value) => throw new NotSupportedException();
    public override void Write(byte[] buffer, int offset, int count) => throw new NotSupportedException();
    public override int Read(byte[] buffer, int offset, int count) => ReadAsync(buffer, offset, count, CancellationToken.None).GetAwaiter().GetResult();
}

/// <summary>Content-Length 正文（length 为 -1 时读到连接关闭）</summary>
internal sealed class LengthStream : ReadOnlyBodyStream
{
    private readonly BufferedPipeReader r;
    private long remaining;

    public LengthStream(BufferedPipeReader r, long length)
    {
        this.r = r;
        remaining = length;
    }

    public override async Task<int> ReadAsync(byte[] buffer, int offset, int count, CancellationToken ct)
    {
        if (remaining == 0) return 0;
        var want = remaining < 0 ? count : (int)Math.Min(count, remaining);
        var n = await r.ReadAsync(buffer, offset, want, ct).ConfigureAwait(false);
        if (n == 0)
        {
            if (remaining > 0) throw new ChannelException("响应体不完整");
            remaining = 0;
            return 0;
        }
        if (remaining > 0) remaining -= n;
        return n;
    }
}

/// <summary>chunked 正文</summary>
internal sealed class ChunkedStream : ReadOnlyBodyStream
{
    private readonly BufferedPipeReader r;
    private long chunkLeft;
    private bool done;

    public ChunkedStream(BufferedPipeReader r) { this.r = r; }

    public override async Task<int> ReadAsync(byte[] buffer, int offset, int count, CancellationToken ct)
    {
        if (done) return 0;
        if (chunkLeft == 0)
        {
            var line = await r.ReadLineAsync(ct).ConfigureAwait(false) ?? throw new ChannelException("chunked 响应不完整");
            var semi = line.IndexOf(';');
            if (semi >= 0) line = line.Substring(0, semi);
            if (!long.TryParse(line.Trim(), NumberStyles.HexNumber, CultureInfo.InvariantCulture, out chunkLeft) || chunkLeft < 0)
                throw new ChannelException("chunked 块长度不正确");
            if (chunkLeft == 0)
            {
                // 跳过结尾的 trailer
                while (true)
                {
                    var t = await r.ReadLineAsync(ct).ConfigureAwait(false);
                    if (string.IsNullOrEmpty(t)) break;
                }
                done = true;
                return 0;
            }
        }
        var n = await r.ReadAsync(buffer, offset, (int)Math.Min(count, chunkLeft), ct).ConfigureAwait(false);
        if (n == 0) throw new ChannelException("chunked 响应不完整");
        chunkLeft -= n;
        if (chunkLeft == 0) await r.ReadLineAsync(ct).ConfigureAwait(false);
        return n;
    }
}
