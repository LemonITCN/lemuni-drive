using System.IO;
using System.Text;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media.Imaging;
using TK = LemuniDrive.Theme.K;
using WinForms = System.Windows.Forms;

namespace LemuniDrive;

/// <summary>本机文件 / 目录选择（系统对话框；自测时不弹）</summary>
internal static class LocalDialogs
{
    public static string? PickFolder(string title, string? start)
    {
        if (Dialog.Suppress) return null;
        using var d = new WinForms.FolderBrowserDialog { Description = title, ShowNewFolderButton = true };
        if (start != null && Directory.Exists(start)) d.SelectedPath = start;
        return d.ShowDialog() == WinForms.DialogResult.OK ? d.SelectedPath : null;
    }

    public static string[]? PickFiles(string title)
    {
        if (Dialog.Suppress) return null;
        var d = new Microsoft.Win32.OpenFileDialog { Title = title, Multiselect = true, CheckFileExists = true };
        return d.ShowDialog(Dialog.DefaultOwner) == true ? d.FileNames : null;
    }

    public static string? SaveFile(string title, string name, string filter)
    {
        if (Dialog.Suppress) return null;
        var d = new Microsoft.Win32.SaveFileDialog { Title = title, FileName = name, Filter = filter };
        return d.ShowDialog(Dialog.DefaultOwner) == true ? d.FileName : null;
    }
}

/// <summary>选择统一命名空间里的目录（复制 / 移动的目标、定时任务与挂载的源）</summary>
internal static class RemotePicker
{
    public static string? Pick(string title, string start, string ok, bool allowRoot = false)
    {
        if (Dialog.Suppress)
        {
            Build(title, start, ok, allowRoot, out var d0, out _);
            d0.ShowModal();
            return null;
        }
        Build(title, start, ok, allowRoot, out var d, out var result);
        return d.ShowModal() ? result() : null;
    }

    private static void Build(string title, string start, string ok, bool allowRoot, out Dialog d, out Func<string?> result)
    {
        var dlg = new Dialog(title, 520);
        var current = start.Length > 0 && start.StartsWith("/", StringComparison.Ordinal) ? start : "/";
        var pathField = new Field(current, "/", mono: true);
        var list = new ListBox { Height = 300 };
        var status = K.Faint("");
        void Load(string p)
        {
            current = p;
            pathField.Text = p;
            list.Items.Clear();
            status.Text = "";
            Ui.Run(async () =>
            {
                try
                {
                    var r = await AppState.Api.Get("/fs/list", Api.Q("path", p, "limit", "1000"), 60000);
                    if (p != "/")
                    {
                        var up = new ListBoxItem { Content = K.Row(8, K.Icon("up", 14, TK.Text2), K.Text("..", 12.5)), Tag = UPath.Parent(p), Padding = new Thickness(6, 4, 6, 4) };
                        list.Items.Add(up);
                    }
                    foreach (var e in r.ArrOrEmpty("items").Objs().Where(e => e.Bool("is_dir") || e.Str("kind").Length > 0).OrderBy(e => e.Str("name"), StringComparer.CurrentCultureIgnoreCase))
                        list.Items.Add(new ListBoxItem
                        {
                            Content = K.Row(8, K.Icon(e.Str("kind") == "remote" ? "server" : e.Str("kind") == "storage" ? "cloud" : "folder", 14, e.Str("kind").Length > 0 ? TK.Accent : TK.Warning), K.Text(e.Str("name"), 12.5)),
                            Tag = e.Str("path"), Padding = new Thickness(6, 4, 6, 4),
                        });
                    if (list.Items.Count == 0) status.Text = L.T("files.empty_folder");
                }
                catch (Exception e) { status.Text = Errors.Text(e); }
            });
        }
        list.MouseDoubleClick += (_, _) =>
        {
            if (list.SelectedItem is ListBoxItem { Tag: string p }) Load(p);
        };
        pathField.Submitted += () => Load(pathField.Text.Trim().Length == 0 ? "/" : pathField.Text.Trim());
        dlg.SetBody(K.Col(8, K.FormRow(L.T("picker.path"), pathField, labelWidth: 60), K.Box(list, TK.Input, 6, TK.Border, new Thickness(2)), status));
        string? chosen = null;
        dlg.AddButton(L.T("common.cancel"), dlg.Cancel);
        dlg.AddButton(ok, () =>
        {
            var p = pathField.Text.Trim();
            if (list.SelectedItem is ListBoxItem { Tag: string sel } && sel != UPath.Parent(current)) p = sel;
            if (!p.StartsWith("/", StringComparison.Ordinal) || (p == "/" && !allowRoot))
            {
                dlg.ShowError(L.T("picker.invalid"));
                return;
            }
            chosen = p;
            dlg.Accept();
        }, BtnKind.Primary);
        Load(current);
        d = dlg;
        result = () => chosen;
    }
}

/// <summary>属性（路径、存储、大小、修改时间、驱动 ID、哈希、直链）</summary>
internal static class InfoDialog
{
    public static void Open(JObj entry)
    {
        var d = new Dialog(entry.Str("name"), 520);
        var rows = K.Col(0);
        var hashOut = K.Selectable("", 11.5, TK.Text2, mono: true);
        var linkOut = K.Selectable("", 11.5, TK.Text2, mono: true);
        hashOut.Visibility = Visibility.Collapsed;
        linkOut.Visibility = Visibility.Collapsed;
        void Render(JObj e)
        {
            rows.Children.Clear();
            void Row(string label, string value, bool mono = false)
            {
                if (value.Length == 0) return;
                rows.Children.Add(K.FormRow(label, K.Selectable(value, 12, TK.Text, mono: mono), labelWidth: 100));
            }
            Row(L.T("info.path"), e.Str("path"), true);
            Row(L.T("info.storage"), e.Str("storage", UPath.Segments(e.Str("path")).FirstOrDefault() ?? ""));
            Row(L.T("files.col_kind"), e.Bool("is_dir") ? L.T("files.kind_folder") : e.Str("mime", L.T("files.kind_file")));
            if (!e.Bool("is_dir")) Row(L.T("files.col_size"), e.Long("size", -1) >= 0 ? $"{Fmt.Bytes(e.Long("size"))} ({Fmt.N(e.Long("size"))} B)" : "—");
            Row(L.T("files.col_modified"), Fmt.Date(e["mod_time"]));
            Row(L.T("info.driver_id"), e.Str("id"), true);
            if (e.Bool("pinned")) Row(L.T("info.pinned"), L.T("common.yes"));
            foreach (var kv in e.ObjOrEmpty("hashes")) Row(kv.Key.ToUpperInvariant(), Json.AsString(kv.Value), true);
        }
        Render(entry);
        var actions = K.Row(6);
        if (!entry.Bool("is_dir"))
        {
            foreach (var algo in new[] { "md5", "sha1", "sha256" })
            {
                var a = algo;
                actions.Children.Add(K.Button(a.ToUpperInvariant(), () => Ui.Run(async () =>
                {
                    hashOut.Visibility = Visibility.Visible;
                    hashOut.Text = L.T("info.computing");
                    try
                    {
                        var r = await AppState.Api.Get("/fs/hash", Api.Q("path", entry.Str("path"), "algo", a), 600000);
                        hashOut.Text = a.ToUpperInvariant() + ": " + r.Str("hash");
                    }
                    catch (Exception e) { hashOut.Text = Errors.Text(e); }
                }), "check", BtnKind.Ghost));
            }
            actions.Children.Add(K.Button(L.T("info.get_link"), () => Ui.Run(async () =>
            {
                linkOut.Visibility = Visibility.Visible;
                linkOut.Text = L.T("info.computing");
                try
                {
                    var r = await AppState.Api.Post("/fs/link", Json.O("path", entry.Str("path"), "expires_seconds", 900, "download", true));
                    Clipboard2.SetText(r.Str("url"));
                    linkOut.Text = r.Str("url") + "\n" + L.T("info.link_expires", "t", Fmt.Date(r["expires"]));
                }
                catch (Exception e) { linkOut.Text = Errors.Text(e); }
            }), "link", BtnKind.Ghost));
        }
        d.SetBody(K.Col(10, rows, actions.Children.Count > 0 ? K.Row(4, K.Muted(L.T("info.compute_hash")), actions) : null, hashOut, linkOut));
        d.AddButton(L.T("common.close"), d.Accept, BtnKind.Primary);
        d.Loaded += (_, _) => Ui.Run(async () =>
        {
            try { Render(await AppState.Api.Get("/fs/stat", Api.Q("path", entry.Str("path")))); }
            catch { }
        });
        d.ShowModal();
    }
}

/// <summary>分享（驱动原生分享链接，POST /shares）</summary>
internal static class ShareDialog
{
    public static void Open(List<string> paths)
    {
        var d = new Dialog(L.T("files.share"), 480);
        var expiry = K.Combo(new[] { ("86400", L.T("share.1d")), ("604800", L.T("share.7d")), ("2592000", L.T("share.30d")), ("0", L.T("share.never")) }, "604800");
        var password = new Field("", L.T("share.password_ph"));
        var result = K.Selectable("", 12, TK.Text, mono: true);
        result.Visibility = Visibility.Collapsed;
        Btn? create = null;
        d.SetBody(K.Col(10, K.Muted(paths.Count == 1 ? paths[0] : L.T("files.count", "n", paths.Count)),
            K.FormRow(L.T("share.expiry"), K.Left(expiry), labelWidth: 90),
            K.FormRow(L.T("share.password"), password, L.T("share.password_info"), 90), result));
        d.AddButton(L.T("common.close"), d.Cancel);
        create = d.AddButton(L.T("share.create"), () => Ui.Run(async () =>
        {
            d.ClearError();
            try
            {
                var b = Json.O("paths", Json.A(paths), "expires_seconds", int.Parse(K.ComboValue(expiry)));
                if (password.Text.Length > 0) b["password"] = password.Text;
                var r = await AppState.Api.Post("/shares", b);
                var text = r.Str("url") + (r.Str("password").Length > 0 ? "\n" + L.T("share.password") + ": " + r.Str("password") : "");
                result.Text = text;
                result.Visibility = Visibility.Visible;
                Clipboard2.SetText(text);
                if (create != null) create.Visibility = Visibility.Collapsed;
            }
            catch (Exception e) { d.ShowError(e); }
        }), BtnKind.Primary);
        d.ShowModal();
    }
}

/// <summary>内置预览：图片（最多 30 MB）与文本 / 代码 / Markdown（前 512 KB）</summary>
internal static class PreviewDialog
{
    public static void Open(JObj entry, Api api, bool image)
    {
        var d = new Dialog(entry.Str("name"), 860, 620, resizable: true);
        var host = new Border { Child = K.Center(K.Spin(20)) };
        d.SetBody(host);
        d.AddButton(L.T("common.close"), d.Accept, BtnKind.Primary);
        d.Loaded += (_, _) => Ui.Run(async () =>
        {
            // 图片先显示 /fs/thumb?size=large（长边 1280，docs/spec.md §15.6），再读原图替换；原图读不了（太大、格式不支持）时留着缩略图
            var thumbShown = false;
            if (image)
            {
                try
                {
                    var tb = ThumbCache.Decode(await api.Thumb(entry.Str("path"), "large"));
                    host.Child = new Image { Source = tb, Stretch = System.Windows.Media.Stretch.Uniform, StretchDirection = StretchDirection.DownOnly };
                    thumbShown = true;
                }
                catch (Exception e) { Log.Info("预览缩略图不可用：" + e.Message); }
            }
            // 超过 30 MB 的原图读不全：有缩略图时就只显示缩略图
            if (thumbShown && entry.Long("size") > 30L * 1024 * 1024) return;
            try
            {
                var max = image ? 30 * 1024 * 1024 : 512 * 1024;
                var data = await api.ReadPrefix(entry.Str("path"), max);
                if (image)
                {
                    var bmp = new BitmapImage();
                    bmp.BeginInit();
                    bmp.CacheOption = BitmapCacheOption.OnLoad;
                    bmp.StreamSource = new MemoryStream(data);
                    bmp.EndInit();
                    bmp.Freeze();
                    host.Child = new Image { Source = bmp, Stretch = System.Windows.Media.Stretch.Uniform, StretchDirection = StretchDirection.DownOnly };
                }
                else
                {
                    var text = new UTF8Encoding(false).GetString(data);
                    var box = new TextBox
                    {
                        Text = text, IsReadOnly = true, AcceptsReturn = true, TextWrapping = TextWrapping.NoWrap, FontSize = 12, VerticalContentAlignment = VerticalAlignment.Top,
                        HorizontalScrollBarVisibility = ScrollBarVisibility.Auto, VerticalScrollBarVisibility = ScrollBarVisibility.Auto, Padding = new Thickness(8),
                    };
                    box.SetResourceReference(Control.FontFamilyProperty, TK.MonoFont);
                    host.Child = box;
                }
            }
            catch (Exception e)
            {
                if (thumbShown) Log.Info("预览原图不可用，保留缩略图：" + e.Message);
                else host.Child = EmptyState.Make("error", L.T("common.load_failed"), Errors.Text(e));
            }
        });
        d.ShowModal();
    }
}
