using System.IO;
using System.Runtime.InteropServices;
using Microsoft.Win32;

namespace LemuniDrive;

/// <summary>
/// 设置 → 通用里的系统集成（docs/desktop.md §5、§8）：登录时打开界面（HKCU\…\Run）、守护进程开机自启（内核的 service install）、
/// 命令行工具（把安装目录里的 bin 加入用户 PATH，bin\lemuni-drive.cmd 转调内核）。都不需要管理员权限。
/// </summary>
internal static class SystemIntegration
{
    private const string RunKey = @"Software\Microsoft\Windows\CurrentVersion\Run";
    private const string RunName = "LemuniDrive";

    public static bool OpenAtLogin
    {
        get
        {
            try
            {
                using var k = Registry.CurrentUser.OpenSubKey(RunKey);
                return k?.GetValue(RunName) is string s && s.IndexOf(IOPath.GetFileName(AppInfo.ExePath), StringComparison.OrdinalIgnoreCase) >= 0;
            }
            catch { return false; }
        }
        set
        {
            using var k = Registry.CurrentUser.CreateSubKey(RunKey);
            if (value) k.SetValue(RunName, $"\"{AppInfo.ExePath}\" --background");
            else k.DeleteValue(RunName, false);
        }
    }

    /// <summary>守护进程开机自启：lemuni-drive-core service install|uninstall（当前用户级）</summary>
    public static async Task<(bool Ok, string Output)> SetDaemonAutostart(bool on)
    {
        var core = Paths.CorePath;
        if (core == null) return (false, L.T("boot.nocore"));
        var (code, output) = await DaemonControl.Run(core, on ? new[] { "service", "install" } : new[] { "service", "uninstall" }, Paths.DataDir);
        return (code == 0, output.Trim());
    }

    /// <summary>守护进程是否已装成开机自启（lemuni-drive-core service status 的退出码）</summary>
    public static async Task<bool> DaemonAutostartInstalled()
    {
        var core = Paths.CorePath;
        if (core == null) return false;
        var (code, output) = await DaemonControl.Run(core, new[] { "service", "status", "--json" }, Paths.DataDir, 15000);
        if (code != 0 || !Json.TryParse(output.Trim(), out var j) || j is not JObj o) return false;
        // user 是给人看的状态：运行中 / 已安装，未运行 / 未安装 / 未知
        var st = o.Str("user");
        return st == "运行中" || st.StartsWith("已安装", StringComparison.Ordinal);
    }

    /// <summary>安装目录里的 bin（安装包放 lemuni-drive.cmd）</summary>
    public static string CliDir => IOPath.Combine(AppInfo.BaseDir, "bin");

    public static bool CliInstalled
    {
        get
        {
            var path = UserPath();
            return path.Split(';').Any(p => string.Equals(p.Trim().TrimEnd('\\'), CliDir.TrimEnd('\\'), StringComparison.OrdinalIgnoreCase));
        }
    }

    private static string UserPath()
    {
        using var k = Registry.CurrentUser.OpenSubKey("Environment");
        return k?.GetValue("Path", "", RegistryValueOptions.DoNotExpandEnvironmentNames) as string ?? "";
    }

    /// <summary>把 bin 加入用户 PATH（保持原来的 REG_EXPAND_SZ 类型），并通知已打开的程序环境变量变了</summary>
    public static string InstallCli()
    {
        if (!File.Exists(IOPath.Combine(CliDir, "lemuni-drive.cmd")))
        {
            // 免安装版没有 bin：现场写一个转调内核的 cmd
            Directory.CreateDirectory(CliDir);
            File.WriteAllText(IOPath.Combine(CliDir, "lemuni-drive.cmd"), "@echo off\r\n\"%~dp0..\\lemuni-drive-core.exe\" %*\r\n");
        }
        if (!CliInstalled)
        {
            var cur = UserPath().TrimEnd(';');
            using var k = Registry.CurrentUser.CreateSubKey("Environment");
            k.SetValue("Path", cur.Length == 0 ? CliDir : cur + ";" + CliDir, RegistryValueKind.ExpandString);
            SendMessageTimeout((IntPtr)0xffff, 0x001A, IntPtr.Zero, "Environment", 0x0002, 3000, out _);
        }
        return IOPath.Combine(CliDir, "lemuni-drive.cmd");
    }

    [DllImport("user32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern IntPtr SendMessageTimeout(IntPtr hWnd, uint msg, IntPtr wParam, string lParam, uint flags, uint timeout, out IntPtr result);
}
