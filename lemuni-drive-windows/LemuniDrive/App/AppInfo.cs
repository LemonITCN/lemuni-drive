using System.Reflection;
using System.Runtime.InteropServices;
using Microsoft.Win32;

namespace LemuniDrive;

/// <summary>程序版本、系统版本、目录</summary>
internal static class AppInfo
{
    /// <summary>界面版本（打包时由 -p:InformationalVersion 写入，与内核同一个版本号，含 -dev 等后缀）</summary>
    public static string Version
    {
        get
        {
            var v = Assembly.GetExecutingAssembly().GetCustomAttribute<AssemblyInformationalVersionAttribute>()?.InformationalVersion;
            return string.IsNullOrEmpty(v) ? "0.0.0-dev" : v!;
        }
    }

    public static string BaseDir => AppDomain.CurrentDomain.BaseDirectory;

    public static string ExePath => Assembly.GetExecutingAssembly().Location;

    /// <summary>例如 Windows 11 23H2 (22631) ARM64</summary>
    public static string OsVersion
    {
        get
        {
            try
            {
                using var k = Registry.LocalMachine.OpenSubKey(@"SOFTWARE\Microsoft\Windows NT\CurrentVersion");
                var build = k?.GetValue("CurrentBuildNumber") as string ?? Environment.OSVersion.Version.Build.ToString();
                var display = k?.GetValue("DisplayVersion") as string ?? k?.GetValue("ReleaseId") as string ?? "";
                var product = k?.GetValue("ProductName") as string ?? "";
                var name = product.IndexOf("Server", StringComparison.OrdinalIgnoreCase) >= 0 ? product
                    : int.TryParse(build, out var b) && b >= 22000 ? "Windows 11" : "Windows 10";
                return $"{name} {display} ({build}) {Arch}".Replace("  ", " ").Trim();
            }
            catch { return Environment.OSVersion.VersionString; }
        }
    }

    public static string Arch => RuntimeInformation.OSArchitecture switch
    {
        Architecture.Arm64 => "ARM64",
        Architecture.X64 => "x64",
        Architecture.X86 => "x86",
        _ => RuntimeInformation.OSArchitecture.ToString(),
    };

    /// <summary>Windows 版本号（构建号），例如 1709 = 16299</summary>
    public static int Build
    {
        get
        {
            try
            {
                using var k = Registry.LocalMachine.OpenSubKey(@"SOFTWARE\Microsoft\Windows NT\CurrentVersion");
                if (int.TryParse(k?.GetValue("CurrentBuildNumber") as string, out var b)) return b;
            }
            catch { }
            return Environment.OSVersion.Version.Build;
        }
    }
}
