using System.Runtime.InteropServices;
using System.Security.Principal;
using Microsoft.Win32;
using Windows.Foundation.Metadata;
using Windows.Security.Cryptography;
using Windows.Storage;
using Windows.Storage.Provider;

namespace LemuniDrive;

/// <summary>
/// 资源管理器里的系统级占位（docs/desktop.md §9.3）：占位文件、按需下载、本地修改上传由守护进程（内核 internal/placeholder）实现；
/// 这里负责外壳集成：
///   - StorageProviderSyncRootManager.Register：导航窗格入口、图标、状态列（同步根 ID LemuniDrive!&lt;SID&gt;!&lt;id&gt;）；
///     注册成功后资源管理器自带「始终保留在此设备上 / 释放空间」，它们只改文件的固定属性，守护进程据此下载或释放；
///   - 注册失败（例如系统组件缺失）时退而在 HKCU 下登记同名的右键菜单（只对同步根目录里的条目显示），由 LemuniDrive.exe --pin / --free 交给守护进程。
/// </summary>
internal static class SyncRootShell
{
    public static string Sid => WindowsIdentity.GetCurrent().User?.Value ?? "";
    public static string IdFor(string rootId) => $"LemuniDrive!{Sid}!{rootId}";

    /// <summary>上一次对账的结果（挂载页显示）：注册失败的同步根 ID → 原因</summary>
    public static readonly Dictionary<string, string> ShellErrors = new(StringComparer.Ordinal);

    public static bool ApiAvailable
    {
        get
        {
            try { return ApiInformation.IsTypePresent("Windows.Storage.Provider.StorageProviderSyncRootManager"); }
            catch { return false; }
        }
    }

    /// <summary>注册一个同步根到资源管理器（已注册则更新）</summary>
    public static async Task Register(JObj root)
    {
        var folder = await StorageFolder.GetFolderFromPathAsync(root.Str("path")).AsTask().ConfigureAwait(true);
        var info = new StorageProviderSyncRootInfo
        {
            Id = IdFor(root.Str("id")),
            Path = folder,
            DisplayNameResource = root.Str("name"),
            IconResource = AppInfo.ExePath + ",0",
            HydrationPolicy = StorageProviderHydrationPolicy.Progressive,
            HydrationPolicyModifier = StorageProviderHydrationPolicyModifier.None,
            PopulationPolicy = StorageProviderPopulationPolicy.Full,
            InSyncPolicy = StorageProviderInSyncPolicy.FileCreationTime | StorageProviderInSyncPolicy.DirectoryCreationTime,
            HardlinkPolicy = StorageProviderHardlinkPolicy.None,
            ShowSiblingsAsGroup = false,
            Version = AppInfo.Version,
            Context = CryptographicBuffer.ConvertStringToBinary(root.Str("id"), BinaryStringEncoding.Utf8),
        };
        // 「始终保留在此设备上」需要 Windows 10 1803 起才有的属性
        if (ApiInformation.IsPropertyPresent("Windows.Storage.Provider.StorageProviderSyncRootInfo", "AllowPinning")) SetAllowPinning(info);
        StorageProviderSyncRootManager.Register(info);
    }

    private static void SetAllowPinning(StorageProviderSyncRootInfo info) => info.AllowPinning = true;

    public static void Unregister(string rootId)
    {
        try { StorageProviderSyncRootManager.Unregister(IdFor(rootId)); }
        catch (Exception e) { Log.Info("注销资源管理器同步根：" + e.Message); }
    }

    /// <summary>卸载时：注销当前用户下本程序的全部同步根，删除右键菜单</summary>
    public static int UnregisterAll()
    {
        foreach (var id in Registered())
        {
            try { StorageProviderSyncRootManager.Unregister(id); }
            catch (Exception e) { Log.Info("注销同步根 " + id + "：" + e.Message); }
        }
        ContextMenu.Update(Array.Empty<string>());
        return 0;
    }

    /// <summary>已注册到资源管理器的本程序同步根（当前用户）</summary>
    public static List<string> Registered()
    {
        var prefix = $"LemuniDrive!{Sid}!";
        try { return StorageProviderSyncRootManager.GetCurrentSyncRoots().Select(r => r.Id).Where(id => id.StartsWith(prefix, StringComparison.OrdinalIgnoreCase)).ToList(); }
        catch { return new List<string>(); }
    }

    /// <summary>
    /// 与守护进程的同步根对账：守护进程有而资源管理器没有的注册上；注册失败的登记右键菜单作为退路。
    /// 资源管理器里有而守护进程没有的（换了数据目录、手动删了配置）只记日志，不自动注销。
    /// </summary>
    public static async Task Reconcile()
    {
        if (AppState.IsManaging || !AppState.Has("syncroots")) return;
        List<JObj> roots;
        try { roots = await Api.Local.Items("/fp/syncroots"); }
        catch (Exception e)
        {
            Log.Info("读取同步根失败：" + e.Message);
            return;
        }
        AppState.SyncRoots = roots;
        ShellErrors.Clear();
        var fallback = new List<string>();
        if (!ApiAvailable)
        {
            foreach (var r in roots) ShellErrors[r.Str("id")] = L.T("win.fp.shell_unavailable");
            fallback.AddRange(roots.Select(r => r.Str("path")));
        }
        else
        {
            foreach (var r in roots)
            {
                try { await Register(r); }
                catch (Exception e)
                {
                    ShellErrors[r.Str("id")] = e.Message;
                    fallback.Add(r.Str("path"));
                    Log.Error($"注册资源管理器同步根 {r.Str("id")} 失败：{e.Message}");
                }
            }
            var known = roots.Select(r => IdFor(r.Str("id"))).ToHashSet(StringComparer.OrdinalIgnoreCase);
            foreach (var id in Registered().Where(id => !known.Contains(id))) Log.Info("资源管理器里有守护进程没有记录的同步根：" + id);
        }
        ContextMenu.Update(fallback);
        AppState.Changed.Notify();
    }

    /// <summary>右键菜单（退路）：HKCU\Software\Classes\{*,Directory}\shell\LemuniDrive.Pin|Free，AppliesTo 限定在同步根目录里</summary>
    public static class ContextMenu
    {
        private const string PinKey = "LemuniDrive.Pin", FreeKey = "LemuniDrive.Free";
        private static readonly string[] Classes = { "*", "Directory" };

        public static void Update(IReadOnlyCollection<string> paths)
        {
            try
            {
                foreach (var cls in Classes)
                    foreach (var key in new[] { PinKey, FreeKey })
                        Registry.CurrentUser.DeleteSubKeyTree($@"Software\Classes\{cls}\shell\{key}", false);
                if (paths.Count == 0) return;
                // AQS：System.ItemPathDisplay:~<"前缀" 表示路径以它开头（只在同步根里的条目上显示）
                var applies = string.Join(" OR ", paths.Select(p => $"System.ItemPathDisplay:~<\"{p.TrimEnd('\\')}\\\""));
                foreach (var cls in Classes)
                {
                    Write(cls, PinKey, L.T("win.fp.keep"), "--pin", applies);
                    Write(cls, FreeKey, L.T("win.fp.free"), "--free", applies);
                }
            }
            catch (Exception e) { Log.Error("登记右键菜单失败：" + e.Message); }
            finally { SHChangeNotify(0x08000000, 0, IntPtr.Zero, IntPtr.Zero); }
        }

        private static void Write(string cls, string key, string text, string arg, string applies)
        {
            using var k = Registry.CurrentUser.CreateSubKey($@"Software\Classes\{cls}\shell\{key}");
            k.SetValue("MUIVerb", text);
            k.SetValue("Icon", AppInfo.ExePath + ",0");
            k.SetValue("AppliesTo", applies);
            k.SetValue("MultiSelectModel", "Player");
            using var c = k.CreateSubKey("command");
            c.SetValue("", $"\"{AppInfo.ExePath}\" {arg} \"%1\"");
        }

        [DllImport("shell32.dll")]
        private static extern void SHChangeNotify(int eventId, int flags, IntPtr item1, IntPtr item2);
    }
}

/// <summary>LemuniDrive.exe --pin / --free &lt;本机路径&gt;：右键菜单（退路）交给守护进程，失败时弹出原因</summary>
internal static class ShellVerbs
{
    public static int Run(string path, bool pin)
    {
        try
        {
            var task = pin
                ? Api.Local.Post("/fp/syncroots/pin", Json.O("path", path, "pinned", true), null, 60000)
                : Api.Local.Post("/fp/syncroots/free", Json.O("path", path), null, 600000);
            task.GetAwaiter().GetResult();
            return 0;
        }
        catch (Exception e)
        {
            System.Windows.Forms.MessageBox.Show(Errors.Text(e), "LemuniDrive", System.Windows.Forms.MessageBoxButtons.OK, System.Windows.Forms.MessageBoxIcon.Warning);
            return 1;
        }
    }
}
