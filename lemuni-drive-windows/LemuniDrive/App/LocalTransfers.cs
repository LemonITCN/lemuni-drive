using System.IO;

namespace LemuniDrive;

/// <summary>界面里进行的一次上传 / 下载（只在「管理服务器」模式下用：任务若交给守护进程，会在远程服务器上运行，读不到本机文件）</summary>
internal sealed class LocalJob
{
    public readonly string Id = "local-" + Guid.NewGuid().ToString("N").Substring(0, 8);
    public string Kind = "upload";
    public string Name = "";
    public string Remote = "";
    public string LocalPath = "";
    public long Done, Total = -1;
    public int Files, FilesDone;
    public string State = "running";
    public string Error = "";
    public DateTime Created = DateTime.Now;
    public CancellationTokenSource Cts = new();
    public double Speed;
    private long lastBytes;
    private DateTime lastAt = DateTime.UtcNow;

    public void Tick()
    {
        var now = DateTime.UtcNow;
        var dt = (now - lastAt).TotalSeconds;
        if (dt < 0.5) return;
        Speed = (Done - lastBytes) / dt;
        lastBytes = Done;
        lastAt = now;
    }

    /// <summary>显示成与守护进程任务相同的形状（传输页统一渲染）</summary>
    public JObj ToTask() => Json.O("id", Id, "local", true, "state", State, "error", Error, "bytes_done", Done, "bytes_total", Total,
        "files_total", Files, "files_done", FilesDone, "speed", Speed, "created", Fmt.Rfc3339(Created),
        "spec", Json.O("kind", Kind, "src", Kind == "upload" ? LocalPath : Remote, "dst", Kind == "upload" ? Remote : LocalPath));
}

/// <summary>界面里的上传 / 下载列表</summary>
internal static class LocalTransfers
{
    public static readonly List<LocalJob> Jobs = new();
    public static readonly Observable Changed = new();

    public static int Active => Jobs.Count(j => j.State == "running");

    public static void Add(LocalJob j)
    {
        Jobs.Insert(0, j);
        Changed.Notify();
        AppState.Changed.Notify();
    }

    public static void ClearFinished()
    {
        Jobs.RemoveAll(j => j.State != "running");
        Changed.Notify();
    }

    public static void Cancel(string id) => Jobs.FirstOrDefault(j => j.Id == id)?.Cts.Cancel();

    private static void Finish(LocalJob j, Exception? e)
    {
        j.State = e == null ? "done" : e is OperationCanceledException ? "canceled" : "failed";
        j.Error = e == null || e is OperationCanceledException ? "" : Errors.Text(e);
        Changed.Notify();
        AppState.Changed.Notify();
    }

    /// <summary>上传本机文件与文件夹到 dir（大于 32 MB 的文件走断点续传）</summary>
    public static void Upload(IEnumerable<string> paths, string dir, string conflict, Api api, Action? done = null)
    {
        foreach (var p in paths)
        {
            var j = new LocalJob { Kind = "upload", Name = IOPath.GetFileName(p.TrimEnd('\\')), Remote = dir, LocalPath = p };
            Add(j);
            Ui.Run(async () =>
            {
                try
                {
                    var files = Directory.Exists(p) ? Directory.GetFiles(p, "*", SearchOption.AllDirectories).ToList() : new List<string> { p };
                    j.Files = files.Count;
                    j.Total = files.Sum(f => new FileInfo(f).Length);
                    var root = Directory.Exists(p) ? UPath.Join(dir, j.Name) : dir;
                    if (Directory.Exists(p))
                    {
                        await Mkdir(api, root);
                        foreach (var d in Directory.GetDirectories(p, "*", SearchOption.AllDirectories).OrderBy(x => x.Length))
                            await Mkdir(api, UPath.Join(root, Rel(p, d)));
                    }
                    long baseBytes = 0;
                    foreach (var f in files)
                    {
                        j.Cts.Token.ThrowIfCancellationRequested();
                        var remote = Directory.Exists(p) ? UPath.Join(root, Rel(p, f)) : UPath.Join(dir, j.Name);
                        var size = new FileInfo(f).Length;
                        var b0 = baseBytes;
                        ProgressHandler prog = (n, _) =>
                        {
                            j.Done = b0 + n;
                            j.Tick();
                            Ui.Coalesce(j, Changed.Notify);
                        };
                        var mod = File.GetLastWriteTimeUtc(f);
                        if (size > 32L * 1024 * 1024) await api.ResumableUpload(f, remote, conflict, mod, prog, j.Cts.Token);
                        else await api.Upload(f, remote, conflict, mod, prog, j.Cts.Token);
                        baseBytes += size;
                        j.FilesDone++;
                    }
                    j.Done = j.Total;
                    Finish(j, null);
                    done?.Invoke();
                }
                catch (Exception e) { Finish(j, e); }
            });
        }
    }

    private static string Rel(string root, string p) => p.Substring(root.TrimEnd('\\').Length).TrimStart('\\').Replace('\\', '/');

    private static async Task Mkdir(Api api, string path)
    {
        try { await api.Post("/fs/mkdir", Json.O("path", path)); }
        catch (ApiError e) when (e.Status == 409 || e.Code == "exists") { }
    }

    /// <summary>下载一个文件到本机（流式）</summary>
    public static void Download(JObj entry, string localFile, Api api)
    {
        var j = new LocalJob { Kind = "download", Name = entry.Str("name"), Remote = entry.Str("path"), LocalPath = localFile, Files = 1, Total = entry.Long("size", -1) };
        Add(j);
        Ui.Run(async () =>
        {
            try
            {
                await api.Download(entry.Str("path"), localFile, (n, total) =>
                {
                    j.Done = n;
                    if (total > 0) j.Total = total;
                    j.Tick();
                    Ui.Coalesce(j, Changed.Notify);
                }, j.Cts.Token);
                j.FilesDone = 1;
                Finish(j, null);
            }
            catch (Exception e) { Finish(j, e); }
        });
    }
}
