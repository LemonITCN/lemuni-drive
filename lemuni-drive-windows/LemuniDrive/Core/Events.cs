using System.Text;

namespace LemuniDrive;

/// <summary>SSE 增量解析（spec §15.3）：按空行分帧，event: 类型，data: 可多行，: 开头的是注释（保活）。按字节找换行，多字节字符被拆开也没关系。</summary>
internal sealed class SseParser
{
    private readonly List<byte> pending = new();
    private string ev = "";
    private readonly List<string> data = new();

    public List<(string Type, string Data)> Feed(byte[] chunk, int count)
    {
        var outList = new List<(string, string)>();
        for (var i = 0; i < count; i++)
        {
            var b = chunk[i];
            if (b != (byte)'\n')
            {
                pending.Add(b);
                continue;
            }
            if (pending.Count > 0 && pending[pending.Count - 1] == (byte)'\r') pending.RemoveAt(pending.Count - 1);
            var line = Encoding.UTF8.GetString(pending.ToArray());
            pending.Clear();
            if (line.Length == 0)
            {
                if (data.Count > 0 || ev.Length > 0) outList.Add((ev.Length == 0 ? "message" : ev, string.Join("\n", data)));
                ev = "";
                data.Clear();
                continue;
            }
            if (line.StartsWith(":", StringComparison.Ordinal)) continue;
            string field, value;
            var c = line.IndexOf(':');
            if (c >= 0)
            {
                field = line.Substring(0, c);
                value = line.Substring(c + 1);
                if (value.StartsWith(" ", StringComparison.Ordinal)) value = value.Substring(1);
            }
            else
            {
                field = line;
                value = "";
            }
            if (field == "event") ev = value;
            else if (field == "data") data.Add(value);
        }
        return outList;
    }
}

/// <summary>事件流长连接（GET /api/v1/events）：断开后每 2 秒重连（docs/desktop.md §3「断线」）。回调在后台线程。</summary>
internal sealed class EventStream
{
    private readonly Action<string, JObj> onEvent;
    private readonly Action<bool> onState;
    private CancellationTokenSource? cts;

    public EventStream(Action<string, JObj> onEvent, Action<bool> onState)
    {
        this.onEvent = onEvent;
        this.onState = onState;
    }

    public void Start()
    {
        if (cts != null) return;
        cts = new CancellationTokenSource();
        var token = cts.Token;
        Task.Run(() => Loop(token));
    }

    public void Stop()
    {
        cts?.Cancel();
        cts = null;
    }

    private async Task Loop(CancellationToken ct)
    {
        while (!ct.IsCancellationRequested)
        {
            var connected = false;
            try
            {
                using var resp = await PipeHttp.SendAsync("GET", Api.Local.Target("/events"), new[] { new KeyValuePair<string, string>("Accept", "text/event-stream") }, null, 10000, ct).ConfigureAwait(false);
                if (resp.Head.Status != 200) throw new ChannelException("events " + resp.Head.Status);
                connected = true;
                onState(true);
                var parser = new SseParser();
                var buf = new byte[32 * 1024];
                while (!ct.IsCancellationRequested)
                {
                    // 服务端每 30 秒左右发一次保活注释；90 秒没有任何数据视为断开
                    using var idle = CancellationTokenSource.CreateLinkedTokenSource(ct);
                    idle.CancelAfter(90000);
                    using var reg = idle.Token.Register(resp.Dispose);
                    var n = await resp.Body.ReadAsync(buf, 0, buf.Length, idle.Token).ConfigureAwait(false);
                    if (n <= 0) break;
                    foreach (var (type, data) in parser.Feed(buf, n))
                    {
                        Json.TryParse(data, out var j);
                        try { onEvent(type, j as JObj ?? new JObj()); }
                        catch (Exception e) { Log.Error("处理事件出错：" + e.Message); }
                    }
                }
            }
            catch (Exception) when (ct.IsCancellationRequested) { return; }
            catch (Exception e)
            {
                if (connected) Log.Info("事件流断开：" + e.Message);
            }
            if (connected || !ct.IsCancellationRequested) onState(false);
            try { await Task.Delay(2000, ct).ConfigureAwait(false); }
            catch (OperationCanceledException) { return; }
        }
    }
}
