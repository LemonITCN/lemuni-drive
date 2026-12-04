using System.Diagnostics;
using System.IO;
using System.Text;

namespace LemuniDrive;

/// <summary>数据目录、内核位置（docs/desktop.md §3、§4.2、§5）</summary>
internal static class Paths
{
    /// <summary>默认数据目录 %LOCALAPPDATA%\LemuniDrive（与内核 datadir.Default 一致）</summary>
    public static string DefaultDataDir => IOPath.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "LemuniDrive");

    /// <summary>当前数据目录：--data 参数（自测）、环境变量 LEMUNI_DATA_DIR，否则默认</summary>
    public static string DataDir = ResolveDataDir();

    private static string ResolveDataDir()
    {
        var env = Environment.GetEnvironmentVariable("LEMUNI_DATA_DIR");
        return string.IsNullOrWhiteSpace(env) ? DefaultDataDir : IOPath.GetFullPath(Environment.ExpandEnvironmentVariables(env!));
    }

    /// <summary>内核：环境变量 LEMUNI_CORE，否则程序目录里的 lemuni-drive-core.exe；不存在时为 null</summary>
    public static string? CorePath
    {
        get
        {
            var env = Environment.GetEnvironmentVariable("LEMUNI_CORE");
            if (!string.IsNullOrWhiteSpace(env)) return IOPath.GetFullPath(Environment.ExpandEnvironmentVariables(env!));
            var p = IOPath.Combine(AppInfo.BaseDir, "lemuni-drive-core.exe");
            return File.Exists(p) ? p : null;
        }
    }

    public static string LogsDir => IOPath.Combine(DataDir, "logs");
    public static string ConsoleLog => IOPath.Combine(LogsDir, "daemon-console.log");
    /// <summary>界面自己的偏好（不进守护进程）</summary>
    public static string UiPrefs => IOPath.Combine(DataDir, "ui.json");

    public static void Use(string dataDir)
    {
        DataDir = IOPath.GetFullPath(dataDir);
        PipeHttp.PipeName = PipeHttp.PipeNameFor(DataDir);
    }
}

internal sealed class DaemonStartException : Exception
{
    public readonly string Stderr;
    public DaemonStartException(string message, string stderr) : base(message) { Stderr = stderr; }
}

/// <summary>守护进程的拉起、停止与状态判断</summary>
internal static class DaemonControl
{
    /// <summary>lemuni-drive-core daemon --detach --data &lt;目录&gt;：就绪后才返回（内核最多等 30 秒）</summary>
    public static async Task Start(string core, string dataDir, int timeoutMs = 45000)
    {
        var (code, output) = await Run(core, new[] { "daemon", "--detach", "--data", dataDir }, dataDir, timeoutMs).ConfigureAwait(false);
        if (code == int.MinValue) throw new DaemonStartException(L.T("boot.start_failed"), L.IsZh ? "后台服务启动超时" : "The background service did not start in time");
        if (code != 0) throw new DaemonStartException(L.T("boot.start_failed"), output.Trim());
    }

    /// <summary>运行内核的一个子命令，返回 (退出码, 标准输出 + 标准错误)；超时返回 int.MinValue</summary>
    public static Task<(int Code, string Output)> Run(string exe, IEnumerable<string> args, string? dataDir, int timeoutMs = 60000) => Task.Run(() =>
    {
        var psi = new ProcessStartInfo(exe, string.Join(" ", args.Select(QuoteArg)))
        {
            UseShellExecute = false, CreateNoWindow = true, RedirectStandardOutput = true, RedirectStandardError = true, RedirectStandardInput = true,
            StandardOutputEncoding = Encoding.UTF8, StandardErrorEncoding = Encoding.UTF8, WorkingDirectory = IOPath.GetDirectoryName(exe) ?? AppInfo.BaseDir,
        };
        if (dataDir != null) psi.EnvironmentVariables["LEMUNI_DATA_DIR"] = dataDir;
        // 内核按 LANG 之类的变量选择输出语言时与界面一致
        psi.EnvironmentVariables["LEMUNI_LANG"] = L.Lang;
        Process p;
        try { p = Process.Start(psi)!; }
        catch (Exception e) { return (-1, (L.IsZh ? "无法运行内核：" : "Cannot run the core: ") + exe + "\n" + e.Message); }
        using (p)
        {
            p.StandardInput.Close();
            var stdout = p.StandardOutput.ReadToEndAsync();
            var stderr = p.StandardError.ReadToEndAsync();
            if (!p.WaitForExit(timeoutMs))
            {
                try { p.Kill(); }
                catch { }
                return (int.MinValue, "");
            }
            Task.WaitAll(new Task[] { stdout, stderr }, 3000);
            var text = (stdout.IsCompleted ? stdout.Result : "") + (stderr.IsCompleted ? stderr.Result : "");
            return (p.ExitCode, text);
        }
    });

    /// <summary>Windows 命令行参数转义（CommandLineToArgvW 规则）</summary>
    public static string QuoteArg(string a)
    {
        if (a.Length > 0 && a.IndexOfAny(new[] { ' ', '\t', '"' }) < 0) return a;
        var sb = new StringBuilder("\"");
        var slashes = 0;
        foreach (var c in a)
        {
            if (c == '\\') { slashes++; continue; }
            if (c == '"') sb.Append('\\', slashes * 2 + 1).Append('"');
            else sb.Append('\\', slashes).Append(c);
            slashes = 0;
        }
        sb.Append('\\', slashes * 2).Append('"');
        return sb.ToString();
    }

    /// <summary>daemon.lock 是否被别的进程锁住（守护进程在运行）。管道连不上而锁被占 = 守护进程卡死。</summary>
    public static bool LockHeld(string dataDir)
    {
        var path = IOPath.Combine(dataDir, "daemon.lock");
        if (!File.Exists(path)) return false;
        try
        {
            using var fs = new FileStream(path, FileMode.Open, FileAccess.ReadWrite, FileShare.ReadWrite | FileShare.Delete);
            fs.Lock(0, 1);
            fs.Unlock(0, 1);
            return false;
        }
        catch (IOException) { return true; }
        catch { return false; }
    }

    /// <summary>
    /// 结束卡死的守护进程（「强制重新启动」）：Windows 上没有按文件锁找进程的简单办法，结束本安装包内核的全部进程
    /// （按可执行文件路径匹配；读不到路径的别的用户进程跳过）。
    /// </summary>
    public static async Task KillCores(string core)
    {
        var name = IOPath.GetFileNameWithoutExtension(core);
        foreach (var p in Process.GetProcessesByName(name))
        {
            using (p)
            {
                try
                {
                    if (p.Id == Process.GetCurrentProcess().Id) continue;
                    // 只结束本安装包的内核（同一个可执行文件），不动别的安装
                    if (!string.Equals(p.MainModule?.FileName, core, StringComparison.OrdinalIgnoreCase)) continue;
                    p.Kill();
                    p.WaitForExit(5000);
                }
                catch { }
            }
        }
        await Task.Delay(500).ConfigureAwait(false);
    }

    /// <summary>等管道消失（停止守护进程后）</summary>
    public static async Task<bool> WaitGone(int timeoutMs = 15000)
    {
        var end = DateTime.UtcNow.AddMilliseconds(timeoutMs);
        while (DateTime.UtcNow < end)
        {
            if (!PipeHttp.Exists()) return true;
            await Task.Delay(200).ConfigureAwait(false);
        }
        return !PipeHttp.Exists();
    }
}

/// <summary>握手（POST /client/hello，docs/desktop.md §4.3）</summary>
internal sealed class Hello
{
    public const int ProtocolVersion = 1;
    public readonly JObj Raw;

    public Hello(JObj raw) { Raw = raw; }

    public string Action => Raw.Str("action", "none");
    public bool Compatible => !Raw.Has("compatible") || Raw.Bool("compatible");
    public string Version => Raw.Str("version");
    public List<string> Features => Raw.Strs("features");
    public bool BundledCore => Raw.Bool("bundled_core");
    public string Message => Raw.Str("message");

    public static async Task<Hello> Perform(string? corePath)
    {
        var body = Json.O("name", "LemuniDrive", "platform", "windows", "version", AppInfo.Version, "protocol", ProtocolVersion, "core_path", corePath ?? "");
        try { return new Hello(await Api.Local.Post("/client/hello", body, null, 10000).ConfigureAwait(false)); }
        catch (ApiError e) when (e.Status == 404)
        {
            // 很旧的守护进程没有握手接口：按协议不兼容处理
            return new Hello(Json.O("action", "upgrade_daemon", "compatible", false, "message", e.Message));
        }
    }
}
