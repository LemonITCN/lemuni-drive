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
    public static double SidebarWidth { get => data.Num("sidebar_width", 248); set => Set("sidebar_width", value); }

    // ---------- 外观（docs/design.md §5） ----------

    /// <summary>强调色：green / blue / indigo / coral / graphite / system</summary>
    public static string Accent { get => data.Str("accent", "green"); set => Set("accent", value); }
    /// <summary>外观：system / light / dark</summary>
    public static string Appearance { get => data.Str("appearance", "system"); set => Set("appearance", value); }
    /// <summary>密度：comfortable / compact</summary>
    public static string Density { get => data.Str("density", "comfortable"); set => Set("density", value); }
    /// <summary>默认视图：cards / list（目录没有记过自己的视图时用）</summary>
    public static string DefaultView { get => data.Str("default_view", "cards") is "list" ? "list" : "cards"; set => Set("default_view", value); }
    public static double DefaultCardSize { get => Browse.ClampCard(data.Num("default_card_size", Browse.DefaultCard)); set => Set("default_card_size", Browse.ClampCard(value)); }
    public static bool ShowHidden { get => data.Bool("show_hidden"); set => Set("show_hidden", value); }
    public static bool ShowExtensions { get => data.Bool("show_extensions", true); set => Set("show_extensions", value); }

    /// <summary>外观偏好变了（强调色、密度、默认视图、隐藏文件、扩展名）：文件窗格重新渲染</summary>
    public static readonly Observable AppearanceChanged = new();

    public static ViewState DefaultViewState => new() { View = DefaultView, Size = DefaultCardSize };

    // ---------- 每个目录的视图、每个存储的上次目录、标签页（docs/design.md §3、§4） ----------

    private const int MaxViews = 400;

    /// <summary>某个目录的显示方式：记过的用记下的，否则用默认值</summary>
    public static ViewState ViewFor(string path) => ViewState.FromJson(data.ObjOrEmpty("views").Obj(path), DefaultViewState);

    /// <summary>记下某个目录的显示方式（与默认值相同就删掉；最多记 400 个目录，超出时丢最早的）</summary>
    public static void SaveView(string path, ViewState v)
    {
        var views = data.Obj("views") ?? new JObj();
        views.Remove(path);
        if (!v.SameAs(DefaultViewState)) views[path] = v.ToJson();
        while (views.Count > MaxViews) views.Remove(views.First().Key);
        data["views"] = views;
        SaveSoon();
    }

    public static string LastDir(string storage) => data.ObjOrEmpty("last_dirs").Str(storage);

    public static void SetLastDir(string storage, string path)
    {
        if (storage.Length == 0) return;
        var m = data.Obj("last_dirs") ?? new JObj();
        if (m.Str(storage) == path) return;
        m[storage] = path;
        data["last_dirs"] = m;
        SaveSoon();
    }

    /// <summary>某个存储上次转存分享的目录（存储内路径，docs/spec.md §8.4「界面」）；没有记过为空</summary>
    public static string ShareDir(string storage) => data.ObjOrEmpty("share_dirs").Str(storage);

    public static void SetShareDir(string storage, string path)
    {
        if (storage.Length == 0) return;
        var m = data.Obj("share_dirs") ?? new JObj();
        m[storage] = path;
        data["share_dirs"] = m;
        SaveSoon();
    }

    /// <summary>「生成 / 导出访问链接」上次选的有效期（docs/spec.md §8.5：秒数，或自定义 "c:数字:单位"）</summary>
    public static string LinkExpiry { get => data.Str("link_expiry"); set => Set("link_expiry", value); }

    /// <summary>标签页与分屏（关闭重开后恢复）</summary>
    public static JObj? Session { get => data.Obj("session"); set { data["session"] = value; SaveSoon(); } }

    /// <summary>列表视图：各列宽度与显示哪些可选列</summary>
    public static JObj ListColumns { get => data.ObjOrEmpty("list_columns"); set { data["list_columns"] = value; SaveSoon(); } }

    private static bool saveQueued;

    /// <summary>频繁变化的偏好（目录、视图）合并到稍后一次写盘</summary>
    public static void SaveSoon()
    {
        if (saveQueued) return;
        saveQueued = true;
        try
        {
            Ui.After(800, () =>
            {
                saveQueued = false;
                Save();
            });
        }
        catch
        {
            saveQueued = false;
            Save();
        }
    }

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
    /// <summary>后台服务发现的客户端新版本（update.available 事件或 /client/update），主窗口顶部横条提示；点过「查看」后不再提示同一版本</summary>
    public static string? UpdateVersion;
    private static string? updateSeen;

    public static List<JObj> RootEntries = new();
    public static readonly Dictionary<string, JObj> Running = new(StringComparer.Ordinal);
    /// 刚结束的任务与结束时间（挡住 5 秒内晚到的进度事件；重试沿用同一 ID，所以只挡一小段时间）。
    private static readonly Dictionary<string, DateTime> finishedTasks = new(StringComparer.Ordinal);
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
        LinkCaps.StorageDrivers.Clear();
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
                // 已结束的任务：旧版守护进程的最后一条进度可能晚于 task.done 到达，忽略，否则浮层留下一条不动的条目
                if (finishedTasks.TryGetValue(id, out var at) && (DateTime.UtcNow - at).TotalSeconds < 5) break;
                var known = Running.TryGetValue(id, out var t);
                if (!known) t = Json.O("id", id);
                foreach (var kv in data) t![kv.Key] = kv.Value;
                Running[id] = t!;
                // 旧版守护进程的进度事件不带 spec：取完整任务，标题才显示得出来
                if (!t!.Has("spec")) Ui.Run(async () => { await RefreshRunning(); Changed.Notify(); });
                break;
            }
            case "task.done":
            {
                var id = data.Str("id");
                Running.Remove(id);
                if (finishedTasks.Count > 500) finishedTasks.Clear();
                finishedTasks[id] = DateTime.UtcNow;
                Ui.Run(async () => { await RefreshRunning(); Changed.Notify(); });
                break;
            }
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
            case "update.available":
                if (data.Bool("available") && data.Str("latest").Length > 0 && data.Str("latest") != updateSeen && Managing == null)
                {
                    UpdateVersion = data.Str("latest");
                    Changed.Notify();
                }
                break;
        }
        try { Event?.Invoke(type, data); }
        catch (Exception e) { Log.Error("事件处理出错：" + e); }
        if (type.StartsWith("task.", StringComparison.Ordinal) || type is "storage.status" or "mount.status" or "server.status") Changed.Notify();
    }

    // ---------- 客户端更新 ----------

    /// <summary>记下 /client/update 的结果（有可以安装的新版本时横条提示）</summary>
    public static void NoteUpdate(JObj u)
    {
        var v = u.Bool("available") && u.Bool("can_install") ? u.Str("latest") : "";
        string? next = v.Length == 0 || v == updateSeen || Managing != null ? null : v;
        if (next == UpdateVersion) return;
        UpdateVersion = next;
        Changed.Notify();
    }

    /// <summary>用户已经看过这个版本的提示</summary>
    public static void DismissUpdate()
    {
        updateSeen = UpdateVersion;
        UpdateVersion = null;
        Changed.Notify();
    }

    public static async Task RefreshUpdate()
    {
        try { NoteUpdate(await Api.Local.Get("/client/update")); }
        catch { }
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
            LinkCaps.Note("/", RootEntries);
            Changed.Notify();
            Ui.Run(() => RefreshCaps());
        }
        catch { }
    }

    /// <summary>侧栏存储卡片的副标题数据（docs/design.md §2）：存储名 → 容量 {used, total}，账号型存储为 {buckets}</summary>
    public static readonly Dictionary<string, JObj> Caps = new(StringComparer.Ordinal);
    private static readonly Dictionary<string, DateTime> capsAt = new(StringComparer.Ordinal);

    /// <summary>取各存储的容量 / 存储桶数（同一存储 60 秒内不重复取，force 除外）；失败的不显示</summary>
    public static async Task RefreshCaps(bool force = false)
    {
        var api = Api;
        var jobs = new List<Task>();
        foreach (var e in RootEntries.Where(x => x.Str("kind") == "storage" && x.Str("status") is "" or "ok"))
        {
            var name = e.Str("name");
            if (!force && capsAt.TryGetValue(name, out var at) && DateTime.UtcNow - at < TimeSpan.FromSeconds(60)) continue;
            capsAt[name] = DateTime.UtcNow;
            var path = e.Str("path");
            var account = Browse.IsAccountDriver(e.Str("driver"));
            jobs.Add(Task.Run(async () =>
            {
                try
                {
                    JObj r;
                    if (account)
                    {
                        var items = await api.Items("/fs/list", Api.Q("path", path, "limit", "1000"), 30000).ConfigureAwait(false);
                        r = Json.O("buckets", items.Count(x => x.Bool("is_dir")));
                    }
                    else r = await api.Get("/quota", Api.Q("path", path), 20000).ConfigureAwait(false);
                    Ui.Post(() =>
                    {
                        Caps[name] = r;
                        Changed.Notify();
                    });
                }
                catch { }
            }));
        }
        if (jobs.Count > 0) await Task.WhenAll(jobs);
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
