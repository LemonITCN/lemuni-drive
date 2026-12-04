namespace LemuniDrive;

/// <summary>
/// 入口。
///   LemuniDrive.exe                         正常运行（单实例；拉起 / 连接后台服务）
///   LemuniDrive.exe --data &lt;目录&gt;           用指定的数据目录（开发）
///   LemuniDrive.exe --pin &lt;路径&gt; | --free &lt;路径&gt;
///                                          资源管理器右键菜单「始终保留在此设备上 / 释放空间」（交给后台服务后退出）
///   LemuniDrive.exe --selftest &lt;输出目录&gt; [--only 名称片段]
///                                          用临时数据目录启动真实内核，离屏渲染各页面为 PNG 并写 report.json（docs/desktop.md §11）
///   --after &lt;pid&gt;                         重启时先等旧进程退出
/// 环境变量 LEMUNI_CORE 指定内核路径（默认同目录的 lemuni-drive-core.exe），LEMUNI_DATA_DIR 指定数据目录。
/// </summary>
internal static class Program
{
    [System.Runtime.InteropServices.DllImport("kernel32.dll")]
    private static extern uint SetErrorMode(uint mode);

    [STAThread]
    private static int Main(string[] args)
    {
        var selftest = Array.IndexOf(args, "--selftest");
        if (selftest >= 0)
        {
            var dir = selftest + 1 < args.Length && !args[selftest + 1].StartsWith("--", StringComparison.Ordinal) ? args[selftest + 1] : "selftest";
            // 自测在无人值守的 CI 上跑：崩溃时不弹 Windows 错误报告对话框（否则进程一直挂着），把异常写进输出目录后退出
            try { SetErrorMode(0x0001 | 0x0002 | 0x8000); }
            catch { }
            AppDomain.CurrentDomain.UnhandledException += (_, e) =>
            {
                try
                {
                    System.IO.Directory.CreateDirectory(dir);
                    System.IO.File.WriteAllText(System.IO.Path.Combine(dir, "crash.txt"), e.ExceptionObject?.ToString() ?? "");
                }
                catch { }
                Environment.Exit(2);
            };
            return SelfTest.Run(dir, args);
        }
        return AppHost.Run(args);
    }
}
