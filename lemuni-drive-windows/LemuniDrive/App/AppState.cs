using System.IO;

namespace LemuniDrive;

/// <summary>界面自己的偏好（%LOCALAPPDATA%\LemuniDrive\ui.json，docs/desktop.md §4.2；不进守护进程）</summary>
internal static class Prefs
{
    private static JObj data = new();
    private static string file = "";

    public static void Load(string path)
    {
        file = path;
        try
        {
            if (File.Exists(path) && Json.Parse(File.ReadAllText(path)) is JObj o) data = o;
        }
        catch (Exception e) { Log.Error("读取界面偏好失败：" + e.Message); }
    }

    public static void Save()
    {
        if (file.Length == 0) return;
        try
        {
            Directory.CreateDirectory(IOPath.GetDirectoryName(file)!);
            var tmp = file + ".tmp";
            File.WriteAllText(tmp, Json.Pretty(data));
            if (File.Exists(file)) File.Delete(file);
            File.Move(tmp, file);
        }
        catch (Exception e) { Log.Error("保存界面偏好失败：" + e.Message); }
    }

    private static void Set(string k, object? v)
    {
        data[k] = v;
        Save();
    }

    /// <summary>语言：system / zh-CN / en</summary>
    public static string Lang { get => data.Str("lang", "system"); set => Set("lang", value); }
    /// <summary>关窗行为：tray / quit（docs/desktop.md §8）</summary>
    public static string CloseAction { get => data.Str("close_action", "tray"); set => Set("close_action", value); }
    public static bool QuitNoticeShown { get => data.Bool("quit_notice_shown"); set => Set("quit_notice_shown", value); }
    public static string FileView { get => data.Str("file_view", "list"); set => Set("file_view", value); }
    public static double SidebarWidth { get => data.Num("sidebar_width", 220); set => Set("sidebar_width", value); }

    public static JObj? WindowBounds { get => data.Obj("window"); set => Set("window", value); }
}

/// <summary>
/// 全局状态：握手结果、事件流、「管理服务器」模式、侧栏与托盘要用的汇总数据。界面线程上读写。
/// </summary>
internal static class AppState
{
    public static Hello? Hello;
    public static JObj Info = new();
    public static bool Connected;
    /// <summary>握手要求重启守护进程（版本不同但兼容）：横条提示</summary>
    public static bool NeedsRestart;
    /// <summary>「管理服务器」模式下当前管理的远程服务器（spec §11）</summary>
    public static JObj? Managing;

    public static List<JObj> RootEntries = new();
    public static readonly Dictionary<string, JObj> Running = new(StringComparer.Ordinal);
    public static JObj Server = new();
    public static List<JObj> Mounts = new();
    public static List<JObj> SyncRoots = new();
    public static List<JObj> Drivers = new();

    /// <summary>事件（类型, 数据），界面线程</summary>
    public static event Action<string, JObj>? Event;
    /// <summary>连接状态、管理模式、存储列表等汇总数据变化</summary>
    public static readonly Observable Changed = new();

    private static EventStream? stream;

    /// <summary>当前页面数据的来源：本机，或经 /remotes/{id}/proxy 转发的服务器</summary>
    public static Api Api => Managing != null ? Api.Local.Proxied(Managing.Long("id")) : Api.Local;

    public static bool IsManaging => Managing != null;

    public static void Manage(JObj? remote)
    {
        Managing = remote;
        Changed.Notify();
    }

    public static bool Has(string feature) => Hello == null || Hello.Features.Count == 0 || Hello.Features.Contains(feature);

    /// <summary>当前身份是否管理员（本机所有者一律是）</summary>
    public static bool IsAdmin => Info.ObjOrEmpty("user").Bool("is_admin") || Info.Bool("local_owner");
    public static bool IsLocalOwner => !IsManaging && Info.Bool("local_owner");

    // ---------- 事件流 ----------

    public static void StartEvents()
    {
        stream?.Stop();
        stream = new EventStream((t, d) => Ui.Post(() => Dispatch(t, d)), up => Ui.Post(() => SetConnected(up)));
        stream.Start();
    }

    public static void StopEvents()
    {
        stream?.Stop();
        stream = null;
    }

    private static void SetConnected(bool up)
    {
        var was = Connected;
        Connected = up;
        if (up && !was)
        {
            // 重连成功后全量刷新（docs/desktop.md §3「断线」）
            Ui.Run(RefreshSummary);
            MainWindow.Instance?.ReloadCurrent();
        }
        if (up != was) Changed.Notify();
    }

    private static void Dispatch(string type, JObj data)
    {
        switch (type)
        {
            case "task.progress":
            {
                var id = data.Str("id");
                if (!Running.TryGetValue(id, out var t)) t = Json.O("id", id);
                foreach (var kv in data) t[kv.Key] = kv.Value;
                Running[id] = t;
                break;
            }
            case "task.done":
                Running.Remove(data.Str("id"));
                break;
            case "storage.status":
                Ui.Run(RefreshRoot);
                break;
            case "fs.changed":
                if (UPath.Segments(data.Str("path")).Count <= 1) Ui.Run(RefreshRoot);
                break;
            case "mount.status":
                Ui.Run(RefreshMounts);
                break;
            case "server.status":
                Ui.Run(RefreshServer);
                break;
        }
        try { Event?.Invoke(type, data); }
        catch (Exception e) { Log.Error("事件处理出错：" + e); }
        if (type.StartsWith("task.", StringComparison.Ordinal) || type is "storage.status" or "mount.status" or "server.status") Changed.Notify();
    }

    // ---------- 汇总数据（侧栏、托盘） ----------

    public static async Task RefreshSummary()
    {
        await Task.WhenAll(RefreshRoot(), RefreshRunning(), RefreshServer(), RefreshMounts());
        try { Info = await Api.Get("/info"); }
        catch { }
        if (Drivers.Count == 0) await LoadDrivers();
        Changed.Notify();
    }

    public static async Task LoadDrivers()
    {
        try { Drivers = await Api.Items("/drivers"); }
        catch { }
    }

    public static async Task RefreshRoot()
    {
        try
        {
            RootEntries = await Api.Items("/fs/list", Api.Q("path", "/"));
            Changed.Notify();
        }
        catch { }
    }

    public static async Task RefreshRunning()
    {
        try
        {
            var list = await Api.Local.Items("/tasks", Api.Q("limit", "200"));
            Running.Clear();
            foreach (var t in list.Where(t => t.Str("state") is "running" or "queued")) Running[t.Str("id")] = t;
        }
        catch { }
    }

    public static async Task RefreshServer()
    {
        try
        {
            Server = await Api.Local.Get("/server");
            Changed.Notify();
        }
        catch { }
    }

    public static async Task RefreshMounts()
    {
        try
        {
            Mounts = await Api.Local.Items("/mounts");
            if (Has("syncroots")) SyncRoots = await Api.Local.Items("/fp/syncroots");
            Changed.Notify();
        }
        catch { }
    }

    /// <summary>需要重新登录的存储数量（托盘状态行）</summary>
    public static int AuthExpiredCount => RootEntries.Count(e => e.Str("status") is "auth_expired" or "needs_login");

    /// <summary>正在传输的数量（侧栏徽标）</summary>
    public static int ActiveCount => Running.Count + LocalTransfers.Active;

    public static double TotalSpeed => Running.Values.Sum(t => t.Num("speed"));
}
