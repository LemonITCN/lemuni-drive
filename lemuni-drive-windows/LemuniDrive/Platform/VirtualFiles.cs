using System.Globalization;
using System.IO;
using System.Runtime.InteropServices;
using System.Text;
using System.Windows.Threading;
using ComTypes = System.Runtime.InteropServices.ComTypes;

namespace LemuniDrive;

/// <summary>
/// 存储 → 资源管理器的复制粘贴与拖出（docs/design.md §7）：系统剪贴板 / 拖放里放「虚拟文件」——
/// CFSTR_FILEDESCRIPTORW 列出文件（文件夹递归展开为相对路径），CFSTR_FILECONTENTS 按序号给出 IStream，
/// 资源管理器真正粘贴（或放下）时才逐个读取，读取时才经本机控制通道从存储下载（按需下载，不先落临时文件）。
/// 另带本程序自己的格式 LemuniDrive.Items（统一路径列表），在本程序里粘贴时直接走 /fs/copy、/fs/move。
/// 支持 IDataObjectAsyncCapability：资源管理器在它自己的后台线程里做复制，不卡它的窗口。
/// </summary>
[ComVisible(true)]
internal sealed class VirtualFileDataObject : ComTypes.IDataObject, IDataObjectAsyncCapability
{
    public const string OwnFormat = "LemuniDrive.Items";
    private static readonly short CfDescriptor = (short)RegisterClipboardFormat("FileGroupDescriptorW");
    private static readonly short CfContents = (short)RegisterClipboardFormat("FileContents");
    private static readonly short CfDropEffect = (short)RegisterClipboardFormat("Preferred DropEffect");
    private static readonly short CfOwn = (short)RegisterClipboardFormat(OwnFormat);
    // 不进剪贴板历史（Win+V）、不同步到云剪贴板、剪贴板监听程序不处理：
    // 这些程序一复制就会来读内容，会让按需下载在复制时就开始
    private static readonly short CfNoMonitor = (short)RegisterClipboardFormat("ExcludeClipboardContentFromMonitorProcessing");
    private static readonly short CfNoHistory = (short)RegisterClipboardFormat("CanIncludeInClipboardHistory");
    private static readonly short CfNoCloud = (short)RegisterClipboardFormat("CanUploadToCloudClipboard");

    private readonly Api api;
    private readonly List<JObj> roots;
    private readonly string ownJson;
    private List<(string Rel, JObj Entry)>? flat;
    private readonly Dictionary<short, byte[]> extra = new();
    private bool asyncMode = true, inOp;

    public VirtualFileDataObject(Api api, List<JObj> items, bool cut)
    {
        this.api = api;
        roots = items;
        extra[CfNoMonitor] = new byte[4];
        extra[CfNoHistory] = new byte[4];
        extra[CfNoCloud] = new byte[4];
        ownJson = Json.Stringify(Json.O("api", api.Prefix, "cut", cut, "items", Json.A(items.Select(i => Json.O("path", i.Str("path"), "name", i.Str("name"), "is_dir", i.Bool("is_dir"), "size", i.Long("size"))))));
    }

    /// <summary>
    /// 展开要给资源管理器的文件清单：文件直接列出，文件夹用 /fs/tree 递归展开（最多 1 万项）。
    /// 只在资源管理器第一次要文件描述时做（复制时不等）。
    /// </summary>
    private List<(string Rel, JObj Entry)> Flat()
    {
        if (flat != null) return flat;
        var list = new List<(string, JObj)>();
        foreach (var r in roots)
        {
            var name = SafeName(r.Str("name"));
            list.Add((name, r));
            if (!r.Bool("is_dir")) continue;
            var root = r.Str("path").TrimEnd('/');
            try
            {
                var tree = Sync.Wait(() => api.Get("/fs/tree", Api.Q("path", root, "limit", "10000"), 300000));
                foreach (var t in tree.ArrOrEmpty("items").Objs())
                {
                    var p = t.Str("path");
                    if (!p.StartsWith(root + "/", StringComparison.Ordinal)) continue;
                    var rel = string.Join("\\", p.Substring(root.Length + 1).Split('/').Select(SafeName));
                    list.Add((name + "\\" + rel, t));
                }
            }
            catch (Exception e) { Log.Error($"展开 {root} 失败：{e.Message}"); }
        }
        flat = list;
        return list;
    }

    /// <summary>Windows 文件名里不允许的字符换成全角近似（只影响落到本机的名字）</summary>
    private static string SafeName(string n)
    {
        var sb = new StringBuilder(n.Length);
        foreach (var c in n)
            sb.Append(c switch { '<' => '＜', '>' => '＞', ':' => '：', '"' => '＂', '\\' => '＼', '|' => '｜', '?' => '？', '*' => '＊', _ => c < 32 ? '_' : c });
        var s = sb.ToString().TrimEnd(' ', '.');
        return s.Length == 0 ? "_" : s;
    }

    // ---------- IDataObject ----------

    private bool Offers(short cf) => cf == CfDescriptor || cf == CfContents || cf == CfDropEffect || cf == CfOwn || extra.ContainsKey(cf);

    public void GetData(ref ComTypes.FORMATETC format, out ComTypes.STGMEDIUM medium)
    {
        medium = default;
        var cf = format.cfFormat;
        if (cf == CfDescriptor && (format.tymed & ComTypes.TYMED.TYMED_HGLOBAL) != 0)
        {
            medium = Hglobal(Descriptor());
            return;
        }
        if (cf == CfContents && (format.tymed & ComTypes.TYMED.TYMED_ISTREAM) != 0)
        {
            var list = Flat();
            var i = format.lindex;
            if (i < 0 || i >= list.Count || list[i].Entry.Bool("is_dir")) throw new COMException("没有这一项", DV_E_LINDEX);
            var stream = new RemoteStream(api, list[i].Entry);
            medium = new ComTypes.STGMEDIUM { tymed = ComTypes.TYMED.TYMED_ISTREAM, unionmember = Marshal.GetComInterfaceForObject(stream, typeof(ComTypes.IStream)) };
            return;
        }
        if ((format.tymed & ComTypes.TYMED.TYMED_HGLOBAL) != 0)
        {
            if (cf == CfDropEffect)
            {
                medium = Hglobal(BitConverter.GetBytes(1)); // DROPEFFECT_COPY：资源管理器不删源（剪切只在本程序里生效）
                return;
            }
            if (cf == CfOwn)
            {
                medium = Hglobal(Encoding.UTF8.GetBytes(ownJson));
                return;
            }
            if (extra.TryGetValue(cf, out var data))
            {
                medium = Hglobal(data);
                return;
            }
        }
        throw new COMException("不支持的格式", DV_E_FORMATETC);
    }

    public void GetDataHere(ref ComTypes.FORMATETC format, ref ComTypes.STGMEDIUM medium) => throw new COMException("不支持", E_NOTIMPL);

    public int QueryGetData(ref ComTypes.FORMATETC format)
    {
        var cf = format.cfFormat;
        if (!Offers(cf)) return DV_E_FORMATETC;
        var want = cf == CfContents ? ComTypes.TYMED.TYMED_ISTREAM : ComTypes.TYMED.TYMED_HGLOBAL;
        return (format.tymed & want) != 0 ? S_OK : DV_E_TYMED;
    }

    public int GetCanonicalFormatEtc(ref ComTypes.FORMATETC formatIn, out ComTypes.FORMATETC formatOut)
    {
        formatOut = formatIn;
        formatOut.ptd = IntPtr.Zero;
        return DATA_S_SAMEFORMATETC;
    }

    /// <summary>资源管理器会写回「Performed DropEffect」「Paste Succeeded」等：存下来（拖放图像的辅助对象还会读回）</summary>
    public void SetData(ref ComTypes.FORMATETC formatIn, ref ComTypes.STGMEDIUM medium, bool release)
    {
        if (medium.tymed == ComTypes.TYMED.TYMED_HGLOBAL && medium.unionmember != IntPtr.Zero)
        {
            var size = (int)GlobalSize(medium.unionmember).ToUInt64();
            var p = GlobalLock(medium.unionmember);
            if (p != IntPtr.Zero)
            {
                var bytes = new byte[size];
                Marshal.Copy(p, bytes, 0, size);
                GlobalUnlock(medium.unionmember);
                extra[formatIn.cfFormat] = bytes;
            }
        }
        if (release) ReleaseStgMedium(ref medium);
    }

    public ComTypes.IEnumFORMATETC EnumFormatEtc(ComTypes.DATADIR direction)
    {
        if (direction != ComTypes.DATADIR.DATADIR_GET) throw new COMException("不支持", E_NOTIMPL);
        ComTypes.FORMATETC F(short cf, ComTypes.TYMED t) => new() { cfFormat = cf, dwAspect = ComTypes.DVASPECT.DVASPECT_CONTENT, lindex = -1, tymed = t };
        return new FormatEnum(new[]
        {
            F(CfDescriptor, ComTypes.TYMED.TYMED_HGLOBAL), F(CfContents, ComTypes.TYMED.TYMED_ISTREAM),
            F(CfDropEffect, ComTypes.TYMED.TYMED_HGLOBAL), F(CfOwn, ComTypes.TYMED.TYMED_HGLOBAL),
            F(CfNoMonitor, ComTypes.TYMED.TYMED_HGLOBAL), F(CfNoHistory, ComTypes.TYMED.TYMED_HGLOBAL), F(CfNoCloud, ComTypes.TYMED.TYMED_HGLOBAL),
        });
    }

    public int DAdvise(ref ComTypes.FORMATETC pFormatetc, ComTypes.ADVF advf, ComTypes.IAdviseSink adviseSink, out int connection)
    {
        connection = 0;
        return OLE_E_ADVISENOTSUPPORTED;
    }

    public void DUnadvise(int connection) => throw new COMException("不支持", OLE_E_ADVISENOTSUPPORTED);

    public int EnumDAdvise(out ComTypes.IEnumSTATDATA enumAdvise)
    {
        enumAdvise = null!;
        return OLE_E_ADVISENOTSUPPORTED;
    }

    // ---------- IDataObjectAsyncCapability ----------

    public void SetAsyncMode(int fDoOpAsync) => asyncMode = fDoOpAsync != 0;
    public void GetAsyncMode(out int pfIsOpAsync) => pfIsOpAsync = asyncMode ? 1 : 0;
    public void StartOperation(IntPtr pbcReserved) => inOp = true;
    public void InOperation(out int pfInAsyncOp) => pfInAsyncOp = inOp ? 1 : 0;
    public void EndOperation(int hResult, IntPtr pbcReserved, uint dwEffects) => inOp = false;

    // ---------- 文件描述（FILEGROUPDESCRIPTORW） ----------

    private byte[] Descriptor()
    {
        var list = Flat();
        using var ms = new MemoryStream();
        using var w = new BinaryWriter(ms, Encoding.Unicode);
        w.Write((uint)list.Count);
        foreach (var (rel, e) in list)
        {
            var dir = e.Bool("is_dir");
            var size = e.Long("size", -1);
            uint flags = 0x00000004 /* FD_ATTRIBUTES */ | 0x00004000 /* FD_PROGRESSUI */ | 0x80000000 /* FD_UNICODE */;
            if (!dir && size >= 0) flags |= 0x00000040; // FD_FILESIZE
            var mt = Fmt.Time(e["mod_time"]);
            if (mt != null) flags |= 0x00000020; // FD_WRITESTIME
            w.Write(flags);
            w.Write(new byte[16]); // clsid
            w.Write(new byte[8]); // sizel
            w.Write(new byte[8]); // pointl
            w.Write(dir ? 0x10u : 0x80u); // FILE_ATTRIBUTE_DIRECTORY / NORMAL
            w.Write(0L); // ftCreationTime
            w.Write(0L); // ftLastAccessTime
            w.Write(mt != null ? mt.Value.ToFileTimeUtc() : 0L);
            var s = dir || size < 0 ? 0UL : (ulong)size;
            w.Write((uint)(s >> 32));
            w.Write((uint)(s & 0xffffffff));
            var name = new char[260];
            var n = rel.Length > 259 ? rel.Substring(0, 259) : rel;
            n.CopyTo(0, name, 0, n.Length);
            w.Write(name);
        }
        w.Flush();
        return ms.ToArray();
    }

    private static ComTypes.STGMEDIUM Hglobal(byte[] data)
    {
        var h = GlobalAlloc(0x0042 /* GMEM_MOVEABLE | GMEM_ZEROINIT */, (UIntPtr)Math.Max(1, data.Length));
        if (h == IntPtr.Zero) throw new OutOfMemoryException();
        var p = GlobalLock(h);
        Marshal.Copy(data, 0, p, data.Length);
        GlobalUnlock(h);
        return new ComTypes.STGMEDIUM { tymed = ComTypes.TYMED.TYMED_HGLOBAL, unionmember = h };
    }

    // ---------- 常量与系统函数 ----------

    private const int S_OK = 0, DATA_S_SAMEFORMATETC = 0x00040130;
    private const int DV_E_FORMATETC = unchecked((int)0x80040064), DV_E_TYMED = unchecked((int)0x80040069), DV_E_LINDEX = unchecked((int)0x80040068);
    private const int E_NOTIMPL = unchecked((int)0x80004001), OLE_E_ADVISENOTSUPPORTED = unchecked((int)0x80040003);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)] private static extern uint RegisterClipboardFormat(string name);
    [DllImport("kernel32.dll")] private static extern IntPtr GlobalAlloc(uint flags, UIntPtr size);
    [DllImport("kernel32.dll")] private static extern IntPtr GlobalLock(IntPtr h);
    [DllImport("kernel32.dll")] private static extern bool GlobalUnlock(IntPtr h);
    [DllImport("kernel32.dll")] private static extern UIntPtr GlobalSize(IntPtr h);
    [DllImport("ole32.dll")] private static extern void ReleaseStgMedium(ref ComTypes.STGMEDIUM medium);
}

/// <summary>IDataObjectAsyncCapability（又名 IAsyncOperation）：告诉资源管理器可以在后台线程里取数据</summary>
[ComImport, Guid("3D8B0590-F691-11d2-8EA9-006097DF5BD4"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
internal interface IDataObjectAsyncCapability
{
    void SetAsyncMode([In] int fDoOpAsync);
    void GetAsyncMode([Out] out int pfIsOpAsync);
    void StartOperation([In] IntPtr pbcReserved);
    void InOperation([Out] out int pfInAsyncOp);
    void EndOperation([In] int hResult, [In] IntPtr pbcReserved, [In] uint dwEffects);
}

/// <summary>格式枚举</summary>
[ComVisible(true)]
internal sealed class FormatEnum : ComTypes.IEnumFORMATETC
{
    private readonly ComTypes.FORMATETC[] formats;
    private int pos;

    public FormatEnum(ComTypes.FORMATETC[] f, int start = 0)
    {
        formats = f;
        pos = start;
    }

    public int Next(int celt, ComTypes.FORMATETC[] rgelt, int[] pceltFetched)
    {
        var n = 0;
        while (n < celt && pos < formats.Length) rgelt[n++] = formats[pos++];
        if (pceltFetched != null && pceltFetched.Length > 0) pceltFetched[0] = n;
        return n == celt ? 0 : 1;
    }

    public int Skip(int celt)
    {
        pos += celt;
        return pos <= formats.Length ? 0 : 1;
    }

    public int Reset()
    {
        pos = 0;
        return 0;
    }

    public void Clone(out ComTypes.IEnumFORMATETC newEnum) => newEnum = new FormatEnum(formats, pos);
}

/// <summary>
/// 资源管理器读取一个文件内容的 IStream：第一次 Read 时才向守护进程请求 /fs/content（跳读时带 Range 重新请求），
/// 边读边给，不落临时文件。读取发生在剪贴板线程（粘贴）或界面线程（拖放）上：等数据时照常处理消息，界面不卡。
/// </summary>
[ComVisible(true)]
internal sealed class RemoteStream : ComTypes.IStream
{
    private readonly Api api;
    private readonly JObj entry;
    private long position;
    private HttpResponse? resp;
    private long respAt = -1;

    public RemoteStream(Api api, JObj entry)
    {
        this.api = api;
        this.entry = entry;
    }

    private void Open()
    {
        Close();
        var headers = new List<KeyValuePair<string, string>> { new("Accept", "*/*") };
        if (position > 0) headers.Add(new("Range", "bytes=" + position.ToString(CultureInfo.InvariantCulture) + "-"));
        var target = api.Target("/fs/content", Api.Q("path", entry.Str("path")));
        var r = Sync.Wait(() => PipeHttp.SendAsync("GET", target, headers, null, 120000, CancellationToken.None));
        if (!r.Head.Ok)
        {
            var body = Sync.Wait(() => r.ReadAllAsync(CancellationToken.None, 1 << 20));
            r.Dispose();
            try { Api.Decode(r.Head, body); }
            catch (Exception e) { throw new COMException(e.Message, unchecked((int)0x80004005)); }
            throw new COMException("读取失败", unchecked((int)0x80004005));
        }
        resp = r;
        respAt = position;
    }

    private void Close()
    {
        resp?.Dispose();
        resp = null;
        respAt = -1;
    }

    public void Read(byte[] pv, int cb, IntPtr pcbRead)
    {
        var total = 0;
        try
        {
            if (resp == null || respAt != position) Open();
            while (total < cb)
            {
                var off = total;
                var n = Sync.Wait(() => resp!.Body.ReadAsync(pv, off, cb - off));
                if (n <= 0)
                {
                    Close();
                    break;
                }
                total += n;
                position += n;
                respAt = position;
            }
        }
        catch (COMException) { throw; }
        catch (Exception e)
        {
            Log.Error($"读取 {entry.Str("path")} 给资源管理器失败：{e.Message}");
            Close();
            throw new COMException(e.Message, unchecked((int)0x80004005));
        }
        if (pcbRead != IntPtr.Zero) Marshal.WriteInt32(pcbRead, total);
    }

    public void Write(byte[] pv, int cb, IntPtr pcbWritten) => throw new COMException("只读", unchecked((int)0x80030005));

    public void Seek(long dlibMove, int dwOrigin, IntPtr plibNewPosition)
    {
        var size = entry.Long("size", -1);
        var p = dwOrigin switch
        {
            0 => dlibMove,
            1 => position + dlibMove,
            2 => (size >= 0 ? size : position) + dlibMove,
            _ => position,
        };
        position = Math.Max(0, p);
        if (plibNewPosition != IntPtr.Zero) Marshal.WriteInt64(plibNewPosition, position);
    }

    public void SetSize(long libNewSize) => throw new COMException("只读", unchecked((int)0x80030005));
    public void CopyTo(ComTypes.IStream pstm, long cb, IntPtr pcbRead, IntPtr pcbWritten) => throw new COMException("不支持", unchecked((int)0x80004001));
    public void Commit(int grfCommitFlags) { }
    public void Revert() { }
    public void LockRegion(long libOffset, long cb, int dwLockType) => throw new COMException("不支持", unchecked((int)0x80030001));
    public void UnlockRegion(long libOffset, long cb, int dwLockType) => throw new COMException("不支持", unchecked((int)0x80030001));

    public void Stat(out ComTypes.STATSTG pstatstg, int grfStatFlag)
    {
        var mt = Fmt.Time(entry["mod_time"]);
        long ft = mt != null ? mt.Value.ToFileTimeUtc() : 0;
        var t = new ComTypes.FILETIME { dwLowDateTime = (int)(ft & 0xffffffff), dwHighDateTime = (int)(ft >> 32) };
        pstatstg = new ComTypes.STATSTG
        {
            type = 2, // STGTY_STREAM
            cbSize = Math.Max(0, entry.Long("size")),
            mtime = t, ctime = t, atime = t,
            pwcsName = (grfStatFlag & 1) != 0 ? null! : entry.Str("name"),
        };
    }

    public void Clone(out ComTypes.IStream ppstm) => throw new COMException("不支持", unchecked((int)0x80004001));
}

/// <summary>
/// 在 COM 回调里同步等异步操作：当前线程有 Dispatcher 时边等边处理消息（界面不卡），否则直接阻塞等待。
/// 操作用 Task.Run 启动，不捕获界面线程的同步上下文。
/// </summary>
internal static class Sync
{
    public static T Wait<T>(Func<Task<T>> f)
    {
        var t = Task.Run(f);
        if (Dispatcher.FromThread(Thread.CurrentThread) is { } d && !t.IsCompleted)
        {
            var frame = new DispatcherFrame();
            t.ContinueWith(_ => frame.Continue = false, TaskScheduler.Default);
            try { Dispatcher.PushFrame(frame); }
            catch (InvalidOperationException) { t.Wait(); }
        }
        return t.GetAwaiter().GetResult();
    }
}

/// <summary>
/// 本程序放到系统剪贴板上的文件（docs/design.md §7）。剪贴板的数据对象由一个专用的 STA 线程持有：
/// 资源管理器粘贴时对数据对象的调用（读文件描述、读内容）都在这个线程上执行，下载再慢也不会卡住主界面。
/// 本程序里粘贴时先看剪贴板序号：还是我们放的那一份就直接用内存里的条目（不经 COM）；否则读资源管理器放的 CF_HDROP 上传。
/// </summary>
internal static class FileClipboard
{
    public sealed class Payload
    {
        public string ApiPrefix = "";
        public bool Cut;
        public List<JObj> Items = new();
        public uint Seq;
    }

    private static Payload? current;
    private static Dispatcher? host;
    private static VirtualFileDataObject? owned;

    private static Dispatcher Host()
    {
        if (host != null) return host;
        using var ready = new ManualResetEventSlim();
        var t = new Thread(() =>
        {
            OleInitialize(IntPtr.Zero);
            host = Dispatcher.CurrentDispatcher;
            ready.Set();
            Dispatcher.Run();
        }) { IsBackground = true, Name = "lemunidrive-clipboard" };
        t.SetApartmentState(ApartmentState.STA);
        t.Start();
        ready.Wait();
        return host!;
    }

    /// <summary>复制 / 剪切选中的条目到系统剪贴板</summary>
    public static bool Set(Api api, List<JObj> items, bool cut)
    {
        var obj = new VirtualFileDataObject(api, items, cut);
        var ok = false;
        try
        {
            ok = (bool)Host().Invoke(new Func<bool>(() =>
            {
                for (var i = 0; i < 10; i++)
                {
                    if (OleSetClipboard(obj) == 0) return true;
                    Thread.Sleep(30);
                }
                return false;
            }));
        }
        catch (Exception e) { Log.Error("写剪贴板失败：" + e.Message); }
        if (!ok) return false;
        owned = obj;
        current = new Payload { ApiPrefix = api.Prefix, Cut = cut, Items = items, Seq = GetClipboardSequenceNumber() };
        return true;
    }

    /// <summary>
    /// 剪贴板上还是本程序放的那一份时返回它。序号变了（别的程序读剪贴板时可能触发延迟渲染）时再读一次本程序的格式核对。
    /// </summary>
    public static Payload? Internal()
    {
        if (current == null) return null;
        if (current.Seq == GetClipboardSequenceNumber()) return current;
        try
        {
            if (System.Windows.Clipboard.GetData(VirtualFileDataObject.OwnFormat) is MemoryStream ms
                && Json.Parse(Encoding.UTF8.GetString(ms.ToArray()).TrimEnd('\0')) is JObj o
                && o.Str("api") == current.ApiPrefix
                && o.ArrOrEmpty("items").Objs().Select(i => i.Str("path")).SequenceEqual(current.Items.Select(i => i.Str("path"))))
            {
                current.Seq = GetClipboardSequenceNumber();
                return current;
            }
        }
        catch { }
        return null;
    }

    /// <summary>剪切粘贴完成后：剪贴板上还是这一份就清空（不能再粘第二次）</summary>
    public static void ConsumeCut()
    {
        if (current is not { Cut: true }) return;
        var seq = current.Seq;
        current = null;
        if (seq == GetClipboardSequenceNumber()) Clear();
    }

    /// <summary>资源管理器复制的本机文件（CF_HDROP）</summary>
    public static string[]? LocalFiles()
    {
        for (var i = 0; i < 5; i++)
        {
            try { return System.Windows.Clipboard.ContainsFileDropList() ? System.Windows.Clipboard.GetFileDropList().Cast<string>().ToArray() : null; }
            catch (COMException) { Thread.Sleep(30); }
            catch { return null; }
        }
        return null;
    }

    public static bool CanPaste => Internal() != null || (LocalFiles()?.Length ?? 0) > 0;

    /// <summary>退出时清掉本程序放的剪贴板内容（数据对象随进程消失，留着会让别的程序粘贴失败）</summary>
    public static void Clear()
    {
        if (owned == null || host == null) return;
        try
        {
            host.Invoke(new Action(() =>
            {
                if (OleIsCurrentClipboard(owned) == 0) OleSetClipboard(null);
            }));
        }
        catch { }
        owned = null;
    }

    [DllImport("ole32.dll")] private static extern int OleInitialize(IntPtr reserved);
    [DllImport("ole32.dll")] private static extern int OleSetClipboard(ComTypes.IDataObject? obj);
    [DllImport("ole32.dll")] private static extern int OleIsCurrentClipboard(ComTypes.IDataObject obj);
    [DllImport("user32.dll")] private static extern uint GetClipboardSequenceNumber();
}

/// <summary>
/// 从本程序拖出条目（到资源管理器、桌面或本程序的另一个窗格）：用 OLE DoDragDrop 拖虚拟文件。
/// 拖动期间 Current 记着被拖的条目，本程序里的放置目标直接读它（不经 COM）。
/// </summary>
internal static class FileDrag
{
    public sealed class Payload
    {
        public string ApiPrefix = "";
        public List<JObj> Items = new();
        public object? Source;
    }

    public static Payload? Current;

    public static void Start(Api api, List<JObj> items, object source)
    {
        if (items.Count == 0 || Current != null) return;
        Current = new Payload { ApiPrefix = api.Prefix, Items = items, Source = source };
        try
        {
            var obj = new VirtualFileDataObject(api, items, false);
            DoDragDrop(obj, new DropSource(), 1 | 2 /* COPY | MOVE */, out _);
        }
        catch (Exception e) { Log.Error("拖出失败：" + e.Message); }
        finally { Current = null; }
    }

    [ComVisible(true)]
    private sealed class DropSource : IDropSource
    {
        public int QueryContinueDrag(int fEscapePressed, uint grfKeyState)
        {
            if (fEscapePressed != 0) return 0x00040101; // DRAGDROP_S_CANCEL
            if ((grfKeyState & 1) == 0) return 0x00040100; // 左键松开：DRAGDROP_S_DROP
            return 0;
        }

        public int GiveFeedback(uint dwEffect) => 0x00040102; // DRAGDROP_S_USEDEFAULTCURSORS
    }

    [ComImport, Guid("00000121-0000-0000-C000-000000000046"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface IDropSource
    {
        [PreserveSig] int QueryContinueDrag(int fEscapePressed, uint grfKeyState);
        [PreserveSig] int GiveFeedback(uint dwEffect);
    }

    [DllImport("ole32.dll")] private static extern int DoDragDrop(ComTypes.IDataObject pDataObj, IDropSource pDropSource, int dwOKEffects, out int pdwEffect);
}
