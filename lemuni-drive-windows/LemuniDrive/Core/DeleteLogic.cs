namespace LemuniDrive;

// 删除确认框里与 WPF 无关的逻辑（docs/spec.md §8.3「删除确认」）：把 /fs/delete-info 的返回整理成确认框该显示什么。
// 单元测试见 Tests/Program.cs DeleteTests。

/// <summary>确认框的显示方案</summary>
internal sealed class DeletePlan
{
    /// <summary>native / emulated / off / mixed；接口调用失败或旧内核没有这个接口时为空（按未知处理）</summary>
    public string Mode = "";
    /// <summary>回收站保留天数；未知时为 0</summary>
    public int Days;
    /// <summary>显示「移到回收站」（回收站关闭时没有）</summary>
    public bool CanTrash = true;
    /// <summary>显示「彻底删除」（没有 purge 权限时没有）</summary>
    public bool CanPurge = true;
    /// <summary>有 LemuniDrive 模拟回收站的条目：「移到回收站」旁显示说明图标 i</summary>
    public bool Emulated;
    /// <summary>mixed 时用模拟回收站的存储名（按出现顺序去重，最多 MaxNames 个）</summary>
    public readonly List<string> EmulatedStorages = new();
    /// <summary>用模拟回收站的存储总数（可能多于 EmulatedStorages）</summary>
    public int EmulatedStorageCount;

    public const int MaxNames = 3;

    public bool Known => Mode.Length > 0;
    public bool Off => Mode == "off";
    /// <summary>两个删除方式都不能用（回收站关闭且没有 purge 权限）：只能取消</summary>
    public bool Nothing => !CanTrash && !CanPurge;

    /// <summary>info 为 null（接口失败）时按未知处理：两个按钮都给，不显示 i</summary>
    public static DeletePlan From(JObj? info)
    {
        var p = new DeletePlan();
        if (info == null) return p;
        p.Mode = info.Str("mode");
        p.Days = Math.Max(0, info.Int("days"));
        p.CanPurge = info.Bool("can_purge", true);
        var items = info.ArrOrEmpty("items").Objs().ToList();
        // 整体 mode 是 off，或者逐条全部 off（mixed 里个别 off 时仍可移到回收站，off 的那几项由内核直接删除）
        p.CanTrash = !(p.Mode == "off" || (items.Count > 0 && items.All(x => x.Str("mode") == "off")));
        if (items.Count > 0 && items.Any(x => !x.Bool("can_purge", true))) p.CanPurge = false;
        if (p.CanTrash)
        {
            var emulated = items.Where(x => x.Str("mode") == "emulated").ToList();
            if (p.Mode == "emulated" || emulated.Count > 0) p.Emulated = true;
            var names = new List<string>();
            foreach (var x in emulated)
            {
                var name = StorageOf(x.Str("path"));
                if (name.Length > 0 && !names.Contains(name)) names.Add(name);
            }
            p.EmulatedStorageCount = names.Count;
            p.EmulatedStorages.AddRange(names.Take(MaxNames));
            // 只有 mixed（各条不同）时说明里才点名是哪些存储；全部是 emulated 时说「这个存储」
            if (p.Mode != "mixed")
            {
                p.EmulatedStorages.Clear();
                p.EmulatedStorageCount = 0;
            }
        }
        return p;
    }

    /// <summary>统一路径的第一段是存储名（/存储名/目录/文件）</summary>
    public static string StorageOf(string path)
    {
        var segs = UPath.Segments(path);
        return segs.Count > 0 ? segs[0] : "";
    }

    /// <summary>点名存储时用的列表文字：「A、B、C」，超过 MaxNames 个时由调用方加「等 N 个」</summary>
    public string NameList(string sep) => string.Join(sep, EmulatedStorages);
    public bool NamesTruncated => EmulatedStorageCount > EmulatedStorages.Count;
}
