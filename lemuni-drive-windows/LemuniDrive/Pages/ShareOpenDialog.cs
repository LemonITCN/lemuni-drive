using System.Diagnostics;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Threading;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>分享链接接口（docs/spec.md §8.4「接口」）。自测换成固定数据。</summary>
internal interface IShareSource
{
    /// <summary>POST /shares/parse {text} → {links}（只解析文本，不联网）</summary>
    Task<JObj> Parse(string text);
    /// <summary>POST /shares/inspect</summary>
    Task<JObj> Inspect(JObj body);
    /// <summary>POST /shares/save → {task}</summary>
    Task<JObj> Save(JObj body);
}

internal sealed class ApiShareSource : IShareSource
{
    public Task<JObj> Parse(string text) => AppState.Api.Post("/shares/parse", Json.O("text", text), null, 15000);
    public Task<JObj> Inspect(JObj body) => AppState.Api.Post("/shares/inspect", body, null, 90000);
    public Task<JObj> Save(JObj body) => AppState.Api.Post("/shares/save", body, null, 60000);
}

/// <summary>在文件窗格粘贴文字时判断是不是分享链接（/shares/parse 只解析文本，不联网；后台服务太旧或出错都当作不是）</summary>
internal static class ShareLinkPaste
{
    public static async Task<bool> Detect(string text)
    {
        if (text.Length > 8000 || text.IndexOf('.') < 0 || text.IndexOf('/') < 0) return false;
        try { return (await ShareOpenDialog.Source.Parse(text)).ArrOrEmpty("links").Count > 0; }
        catch { return false; }
    }
}

/// <summary>
/// 打开分享链接（docs/spec.md §8.4「界面」）：链接与提取码（自动识别）→ 分享信息 → 带勾选框的目录树（逐级展开按需加载、全选、
/// 已选数量与大小、分页「加载更多」）→ 目标位置（默认同网盘第一个可写存储的上次转存目录）、跨网盘时的中转提示与中转存储、同名策略 →
/// 「转存」建 share_save 任务后关闭并展开传输浮层。需要提取码、已失效、需要人工验证、不支持、没有登录存储等都在对话框内显示。
/// 提取码与分享令牌不写日志。
/// </summary>
internal sealed class ShareOpenDialog : Dialog
{
    public static IShareSource Source = new ApiShareSource();
    /// <summary>自测：根目录打开成功后调用（展开目录、勾选条目、换目标位置）</summary>
    public static Action<ShareOpenDialog>? AfterOpen;

    private readonly Field linkField = new("", L.T("shareopen.link_ph"), multiline: true);
    private readonly Field pwField = new("", L.T("shareopen.password_ph"));
    private readonly Btn openBtn;
    private readonly Border linkPickHost = new() { Visibility = Visibility.Collapsed };
    private readonly Border header = new() { Visibility = Visibility.Collapsed };
    private readonly Border content = new();
    private readonly StackPanel rows = new();
    private readonly CheckBox selectAll = new() { VerticalAlignment = VerticalAlignment.Center };
    private readonly TextBlock summary = K.Text("", 12, TK.Text2);
    private readonly TextBlock via = K.Text("", 11.5, TK.Text3);
    private readonly FrameworkElement treeView;
    private readonly Border targetHost = new() { Visibility = Visibility.Collapsed };
    private readonly Field targetField = new("", "/", mono: true);
    private readonly Border crossHost = new() { Visibility = Visibility.Collapsed };
    private readonly Border viaHost = new();
    private readonly Grid viaRow;
    private readonly ComboBox conflict;
    private readonly Btn saveBtn;
    private readonly DispatcherTimer parseTimer;

    private List<JObj> links = new();
    private int linkIndex = -1;
    private JObj? link;
    private string openedKey = "";
    private ShareTree? tree;
    private JObj inspected = new();
    private List<string> canSaveTo = new();
    private ComboBox? viaCombo;
    private bool passwordAuto;
    private bool suppressChecks;
    private bool saving;
    private int seq;
    private ShareState state = ShareState.Idle;
    private readonly Dictionary<ShareNode, CheckBox> checks = new();

    public ShareState State => state;
    public ShareTree? Tree => tree;

    public static void Open(string? text = null) => new ShareOpenDialog(text).ShowModal();

    public ShareOpenDialog(string? text = null) : base(L.T("shareopen.title"), 760, 660, resizable: true)
    {
        MinWidth = 600;
        MinHeight = 480;
        // ---------- 链接与提取码 ----------
        linkField.Height = 52;
        linkField.Box.AcceptsReturn = true;
        linkField.Box.PreviewKeyDown += (_, e) =>
        {
            // 回车打开；Shift + 回车换行（整段粘贴的分享文字可以有多行）
            if (e.Key == Key.Enter && Keyboard.Modifiers == ModifierKeys.None)
            {
                e.Handled = true;
                OpenShare();
            }
        };
        linkField.Changed += _ =>
        {
            parseTimer!.Stop();
            parseTimer.Start();
        };
        pwField.Width = 150;
        pwField.Changed += _ => passwordAuto = false;
        pwField.Submitted += OpenShare;
        openBtn = K.Button(L.T("shareopen.open"), OpenShare, null, BtnKind.Secondary, height: 30);
        var inputs = new Grid();
        inputs.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        inputs.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var linkCol = K.Col(4, K.Text(L.T("shareopen.link"), 11.5, TK.Text2), linkField);
        var pwCol = K.Col(4, K.Text(L.T("shareopen.password"), 11.5, TK.Text2), K.Row(8, pwField, openBtn));
        pwCol.Margin = new Thickness(12, 0, 0, 0);
        pwCol.VerticalAlignment = VerticalAlignment.Top;
        inputs.Children.Add(linkCol);
        Grid.SetColumn(pwCol, 1);
        inputs.Children.Add(pwCol);
        linkPickHost.Margin = new Thickness(0, 8, 0, 0);
        header.Margin = new Thickness(0, 12, 0, 0);

        // ---------- 目录树 ----------
        selectAll.Content = L.T("shareopen.select_all");
        selectAll.Click += (_, _) =>
        {
            if (tree == null) return;
            tree.SetAll(tree.Root.Checked != true);
            SyncChecks();
        };
        var head = ColumnsGrid();
        head.Margin = new Thickness(12, 0, 12, 0);
        head.Height = 32;
        Grid.SetColumnSpan(selectAll, 3);
        head.Children.Add(selectAll);
        var hs = K.Text(L.T("files.col_size"), 11.5, TK.Text3);
        hs.HorizontalAlignment = HorizontalAlignment.Right;
        hs.VerticalAlignment = VerticalAlignment.Center;
        Grid.SetColumn(hs, 4);
        head.Children.Add(hs);
        var hm = K.Text(L.T("files.col_modified"), 11.5, TK.Text3);
        hm.VerticalAlignment = VerticalAlignment.Center;
        hm.Margin = new Thickness(16, 0, 0, 0);
        Grid.SetColumn(hm, 5);
        head.Children.Add(hm);
        var scroll = K.Scroll(rows);
        var foot = K.Row(8, K.Grow(summary), via);
        foot.Margin = new Thickness(12, 0, 12, 0);
        foot.Height = 32;
        var tg = new Grid();
        tg.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        tg.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        tg.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        tg.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        tg.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        tg.Children.Add(head);
        var l1 = K.HLine(TK.Line);
        Grid.SetRow(l1, 1);
        tg.Children.Add(l1);
        Grid.SetRow(scroll, 2);
        tg.Children.Add(scroll);
        var l2 = K.HLine(TK.Line);
        Grid.SetRow(l2, 3);
        tg.Children.Add(l2);
        Grid.SetRow(foot, 4);
        tg.Children.Add(foot);
        treeView = tg;
        var card = K.Box(content, TK.Surface, 12, TK.Line, new Thickness(0), new Thickness(1));
        card.Margin = new Thickness(0, 12, 0, 0);
        card.ClipToBounds = true;

        // ---------- 目标位置 ----------
        targetField.Changed += _ => UpdateTarget();
        var choose = K.Button(L.T("common.choose") + "…", ChooseTarget, "folder", BtnKind.Secondary, height: 28);
        conflict = K.Combo(new[]
        {
            ("rename", L.T("shareopen.conflict.rename")), ("skip", L.T("shareopen.conflict.skip")),
            ("overwrite", L.T("shareopen.conflict.overwrite")), ("error", L.T("shareopen.conflict.error")),
        }, "rename", null, 120);
        viaRow = K.FormRow(L.T("shareopen.via"), K.Left(viaHost), L.T("shareopen.via_info"), 84);
        viaRow.Margin = new Thickness(0, 0, 0, 0);
        crossHost.Margin = new Thickness(0, 0, 0, 10);
        var targetRow = K.FormRow(L.T("shareopen.save_to"), K.Row(8, K.Grow(targetField), choose), null, 84);
        var conflictRow = K.FormRow(L.T("shareopen.conflict"), K.Left(conflict), null, 84);
        conflictRow.Margin = new Thickness(0);
        var conflictAndVia = K.Row(24, conflictRow, viaRow);
        targetHost.Margin = new Thickness(0, 14, 0, 0);
        targetHost.Tag = K.Col(0, targetRow, crossHost, conflictAndVia);

        var body = new Grid();
        for (var i = 0; i < 5; i++) body.RowDefinitions.Add(new RowDefinition { Height = i == 3 ? new GridLength(1, GridUnitType.Star) : GridLength.Auto });
        body.Children.Add(inputs);
        Grid.SetRow(linkPickHost, 1);
        body.Children.Add(linkPickHost);
        Grid.SetRow(header, 2);
        body.Children.Add(header);
        Grid.SetRow(card, 3);
        body.Children.Add(card);
        Grid.SetRow(targetHost, 4);
        body.Children.Add(targetHost);
        SetBody(body);

        AddButton(L.T("common.cancel"), Cancel);
        saveBtn = AddButton(L.T("shareopen.save"), Save, BtnKind.Primary, "download");
        saveBtn.IsEnabled = false;

        parseTimer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(350) };
        parseTimer.Tick += (_, _) =>
        {
            parseTimer.Stop();
            Ui.Run(() => ParseText(true));
        };
        ShowState(ShareState.Idle);
        if (!string.IsNullOrWhiteSpace(text))
        {
            linkField.Text = text!.Trim();
            parseTimer.Stop();
            Loaded += (_, _) => Ui.Run(() => ParseText(true));
        }
        else Loaded += (_, _) => linkField.FocusInput();
    }

    protected override bool CanCancel() => !saving;

    private string ProviderName => link?.Str("provider_name", link.Str("provider")) ?? "";
    private string Provider => link?.Str("provider") ?? "";

    // ================= 识别 =================

    /// <summary>解析文本里的链接（不联网）；认出新的可支持链接时自动打开</summary>
    private async Task ParseText(bool autoOpen)
    {
        var text = linkField.Text.Trim();
        var my = ++seq;
        if (text.Length == 0)
        {
            links = new List<JObj>();
            link = null;
            linkIndex = -1;
            openedKey = "";
            RenderLinkPicker();
            RenderHeader();
            ShowState(ShareState.Idle);
            return;
        }
        JObj r;
        try { r = await Source.Parse(text); }
        catch (Exception e)
        {
            if (my != seq) return;
            ShowError(e);
            return;
        }
        if (my != seq) return;
        links = r.ArrOrEmpty("links").Objs().ToList();
        if (links.Count == 0)
        {
            link = null;
            linkIndex = -1;
            openedKey = "";
            RenderLinkPicker();
            RenderHeader();
            ShowState(ShareState.NoLink);
            return;
        }
        // 默认第一个可支持的链接（与内核 inspect / save 不给 index 时一致）
        var keep = link != null ? links.FindIndex(x => x.Str("url") == link.Str("url")) : -1;
        linkIndex = keep >= 0 ? keep : Math.Max(0, links.FindIndex(x => x.Bool("supported")));
        SelectLink(linkIndex, autoOpen);
    }

    private void SelectLink(int i, bool autoOpen)
    {
        linkIndex = i;
        link = links[i];
        RenderLinkPicker();
        // 提取码：文字里识别到的显示出来（只用于显示；没有改动时不随请求发送，由内核自己识别）
        var found = link.Bool("has_password") ? ShareText.ExtractPassword(linkField.Text, link.Str("url")) : "";
        if (pwField.Text.Length == 0 || passwordAuto)
        {
            pwField.Text = found;
            passwordAuto = found.Length > 0;
        }
        pwField.Placeholder = link.Bool("has_password") && found.Length == 0 ? L.T("shareopen.password_auto") : L.T("shareopen.password_ph");
        RenderHeader();
        if (!link.Bool("supported"))
        {
            openedKey = "";
            ShowState(ShareState.Unsupported);
            return;
        }
        var key = Provider + "|" + link.Str("id") + "|" + link.Str("url");
        if (autoOpen && key != openedKey) OpenShare();
    }

    private void RenderLinkPicker()
    {
        if (links.Count <= 1)
        {
            linkPickHost.Visibility = Visibility.Collapsed;
            linkPickHost.Child = null;
            return;
        }
        var items = links.Select((x, i) => (i.ToString(), L.T("shareopen.which", "n", i + 1) + " · " + x.Str("provider_name", x.Str("provider")) + " · " + ShareText.ShortUrl(x.Str("url"))
            + (x.Bool("supported") ? "" : "（" + L.T("shareopen.unsupported_tag") + "）")));
        var combo = K.Combo(items, linkIndex.ToString(), v =>
        {
            if (int.TryParse(v, out var n) && n != linkIndex && n >= 0 && n < links.Count) SelectLink(n, true);
        }, 360);
        linkPickHost.Child = K.Left(combo);
        linkPickHost.Visibility = Visibility.Visible;
    }

    /// <summary>分享信息：网盘图标与名称、标题、分享者、创建 / 过期时间、文件数与总大小、打开方式</summary>
    private void RenderHeader()
    {
        if (link == null)
        {
            header.Visibility = Visibility.Collapsed;
            return;
        }
        var info = state == ShareState.Ready ? inspected.ObjOrEmpty("info") : new JObj();
        var title = ShareText.Clean(info.Str("title"));
        var meta = new List<string>();
        if (state == ShareState.Ready)
        {
            if (info.Str("owner").Length > 0) meta.Add(L.T("shareopen.owner", "name", ShareText.Clean(info.Str("owner"))));
            if (Fmt.Time(info["created"]) is { } c) meta.Add(L.T("shareopen.created", "t", Fmt.Date(c)));
            meta.Add(Fmt.Time(info["expires"]) is { } x ? L.T("shareopen.expires", "t", Fmt.Date(x)) : L.T("shareopen.never_expires"));
            if (info.Long("file_count", -1) >= 0) meta.Add(L.T("shareopen.files", "n", Fmt.N(info.Long("file_count"))));
            if (info.Long("total_size", -1) >= 0) meta.Add(Fmt.Bytes(info.Long("total_size")));
        }
        else meta.Add(ShareText.ShortUrl(link.Str("url"), 64));
        var titleText = K.Text(title.Length > 0 ? title : state == ShareState.Ready ? L.T("shareopen.untitled") : ProviderName, 14, TK.Text, FontWeights.SemiBold);
        titleText.TextTrimming = TextTrimming.CharacterEllipsis;
        var metaText = K.Text(string.Join(" · ", meta), 12, TK.Text3);
        metaText.TextTrimming = TextTrimming.CharacterEllipsis;
        // 还没打开时标题就是网盘名，不再重复显示网盘徽标
        var name = titleText.Text == ProviderName ? null : K.Badge(ProviderName, TK.Text2, TK.Surface2, 11);
        var top = K.Row(8, K.Grow(titleText), name);
        var brand = CardArt.BrandSquare(Provider, ProviderName, 38, 15);
        brand.VerticalAlignment = VerticalAlignment.Top;
        header.Child = K.Row(12, brand, K.Grow(K.Col(4, top, metaText)));
        header.Visibility = Visibility.Visible;
    }

    // ================= 打开与浏览 =================

    private JObj RequestBody()
    {
        var b = Json.O("text", linkField.Text.Trim());
        if (linkIndex >= 0) b["index"] = linkIndex;
        if (pwField.Text.Trim().Length > 0 && !passwordAuto) b["password"] = pwField.Text.Trim();
        return b;
    }

    private bool PasswordGiven => pwField.Text.Trim().Length > 0 || link?.Bool("has_password") == true;

    private void OpenShare()
    {
        if (linkField.Text.Trim().Length == 0)
        {
            ShowState(ShareState.Idle);
            return;
        }
        if (link == null)
        {
            // 还没解析过（直接点了「打开」）：先解析
            parseTimer.Stop();
            Ui.Run(() => ParseText(true));
            return;
        }
        if (!link.Bool("supported"))
        {
            ShowState(ShareState.Unsupported);
            return;
        }
        openedKey = Provider + "|" + link.Str("id") + "|" + link.Str("url");
        var my = ++seq;
        ClearError();
        ShowState(ShareState.Loading);
        Ui.Run(async () =>
        {
            var b = RequestBody();
            b["depth"] = 1;
            b["max_entries"] = 500;
            try
            {
                var r = await Source.Inspect(b);
                if (my != seq) return;
                inspected = r;
                var root = r.Str("path", link.Str("sub_path", "/"));
                tree = new ShareTree(root.Length == 0 ? "/" : root);
                var info = r.ObjOrEmpty("info");
                tree.InfoFiles = info.Long("file_count", -1);
                tree.InfoSize = info.Long("total_size", -1);
                tree.AddPage(tree.Root, r.ArrOrEmpty("entries").Objs(), r.Str("next_cursor"));
                canSaveTo = r.Strs("can_save_to");
                if (r.Str("provider").Length > 0) link["provider"] = r.Str("provider");
                if (r.Str("provider_name").Length > 0) link["provider_name"] = r.Str("provider_name");
                ShowState(ShareState.Ready);
                AfterOpen?.Invoke(this);
            }
            catch (Exception e)
            {
                if (my != seq) return;
                ShowFailure(e);
            }
        });
    }

    private void ShowFailure(Exception e)
    {
        var err = e as ApiError ?? e.InnerException as ApiError;
        var st = err != null ? ShareText.StateFor(err.Code, PasswordGiven, err.Status) : ShareState.Failed;
        failure = Errors.Text(e);
        failureDetail = err?.Detail ?? new JObj();
        ShowState(st);
    }

    private string failure = "";
    private JObj failureDetail = new();

    /// <summary>展开 / 收起目录；第一次展开时取第一页</summary>
    private void Toggle(ShareNode n)
    {
        if (!n.IsDir) return;
        n.Expanded = !n.Expanded;
        if (n.Expanded && !n.Loaded && !n.Loading) LoadPage(n, "");
        else RenderRows();
    }

    private void LoadPage(ShareNode dir, string cursor)
    {
        if (tree == null) return;
        var t = tree;
        dir.Loading = true;
        dir.Error = null;
        RenderRows();
        Ui.Run(async () =>
        {
            try
            {
                await FetchPage(t, dir, cursor);
            }
            catch (Exception e) { dir.Error = Errors.Text(e); }
            finally { dir.Loading = false; }
            if (tree != t) return;
            RenderRows();
            SyncChecks();
        });
    }

    private async Task FetchPage(ShareTree t, ShareNode dir, string cursor)
    {
        var b = RequestBody();
        b["path"] = dir.Path;
        b["depth"] = 1;
        b["max_entries"] = 500;
        if (cursor.Length > 0) b["cursor"] = cursor;
        var r = await Source.Inspect(b);
        t.AddPage(dir, r.ArrOrEmpty("entries").Objs(), r.Str("next_cursor"));
    }

    // ================= 状态 =================

    private void ShowState(ShareState s)
    {
        state = s;
        RenderHeader();
        targetHost.Visibility = Visibility.Collapsed;
        targetHost.Child = null;
        saveBtn.IsEnabled = false;
        if (s == ShareState.Ready && tree != null)
        {
            content.Child = treeView;
            via.Text = inspected.Str("opened_via") is { Length: > 0 } ov && ov != "anonymous" ? L.T("shareopen.opened_via", "name", ov) : L.T("shareopen.anonymous");
            RenderRows();
            SyncChecks();
            RenderTarget();
            return;
        }
        content.Child = StatePanel(s);
    }

    private FrameworkElement StatePanel(ShareState s)
    {
        var p = ProviderName;
        var list = L.T("shareopen.supported_list");
        Btn? action = null, second = null;
        string icon, title, detail;
        switch (s)
        {
            case ShareState.Loading:
                var col = K.Col(10, K.Center(K.Spin(22)), K.Center(K.Text(L.T("shareopen.state.loading"), 13, TK.Text2)));
                col.HorizontalAlignment = HorizontalAlignment.Center;
                col.VerticalAlignment = VerticalAlignment.Center;
                return col;
            case ShareState.NoLink:
                (icon, title, detail) = ("link", L.T("shareopen.state.nolink"), L.T("shareopen.state.nolink_detail"));
                break;
            case ShareState.Unsupported:
                (icon, title, detail) = ("warning", L.T("shareopen.state.unsupported", "provider", p), L.T("shareopen.state.unsupported_detail", "provider", p, "list", list));
                break;
            case ShareState.NeedPassword:
                (icon, title, detail) = ("lock", L.T("shareopen.state.need_password"), L.T("shareopen.state.need_password_detail"));
                Ui.Post(() => pwField.FocusInput(), DispatcherPriority.Input);
                break;
            case ShareState.WrongPassword:
                (icon, title, detail) = ("lock", L.T("shareopen.state.wrong_password"), L.T("shareopen.state.wrong_password_detail"));
                Ui.Post(() => pwField.FocusInput(), DispatcherPriority.Input);
                break;
            case ShareState.Unavailable:
                (icon, title, detail) = ("error", L.T("shareopen.state.unavailable"), L.T("shareopen.state.unavailable_detail"));
                if (failure.Length > 0 && failure != title) detail = failure + "\n" + detail;
                break;
            case ShareState.Verification:
                (icon, title, detail) = ("shield", L.T("shareopen.state.verification"), L.T("shareopen.state.verification_detail", "provider", p));
                action = K.Button(L.T("shareopen.open_browser"), OpenInBrowser, "open-external", BtnKind.Primary);
                second = K.Button(L.T("common.retry"), OpenShare, "refresh");
                break;
            case ShareState.NoStorage:
                (icon, title, detail) = ("cloud", L.T("shareopen.state.no_storage", "provider", p), L.T("shareopen.state.no_storage_detail", "provider", p));
                action = K.Button(L.T("shareopen.add_storage"), AddStorage, "add", BtnKind.Primary);
                second = K.Button(L.T("common.retry"), OpenShare, "refresh");
                break;
            case ShareState.RateLimited:
                (icon, title, detail) = ("clock", L.T("shareopen.state.rate_limited"), L.T("shareopen.state.rate_limited_detail"));
                action = K.Button(L.T("common.retry"), OpenShare, "refresh");
                break;
            case ShareState.AuthExpired:
                (icon, title, detail) = ("key", L.T("shareopen.state.auth_expired"), L.T("shareopen.state.auth_expired_detail"));
                action = K.Button(L.T("storages.relogin"), Relogin, "key", BtnKind.Primary);
                second = K.Button(L.T("common.retry"), OpenShare, "refresh");
                break;
            case ShareState.OldDaemon:
                (icon, title, detail) = ("warning", L.T("shareopen.state.old_daemon"), L.T("shareopen.state.old_daemon_detail"));
                break;
            case ShareState.Failed:
                (icon, title, detail) = ("error", L.T("shareopen.state.failed"), failure);
                action = K.Button(L.T("common.retry"), OpenShare, "refresh");
                break;
            default:
                (icon, title, detail) = ("link", L.T("shareopen.state.idle"), L.T("shareopen.state.idle_detail", "list", list));
                break;
        }
        var buttons = action == null ? null : second == null ? (FrameworkElement)action : K.Row(8, action, second);
        var big = K.Box(K.Center(K.Icon(icon, 22, s is ShareState.Idle or ShareState.NoLink ? TK.AccentInk : s is ShareState.Unavailable or ShareState.Failed ? TK.Danger : TK.Warning)),
            s is ShareState.Idle or ShareState.NoLink ? TK.AccentSoft : s is ShareState.Unavailable or ShareState.Failed ? TK.DangerSoft : TK.WarningSoft, 14);
        big.Width = 48;
        big.Height = 48;
        var t = K.Text(title, 14, TK.Text, FontWeights.SemiBold, wrap: true);
        var d = K.Text(detail, 12, TK.Text2, wrap: true);
        t.TextAlignment = TextAlignment.Center;
        d.TextAlignment = TextAlignment.Center;
        var panel = K.Col(10, K.Center(big), t, detail.Length > 0 ? d : null, buttons == null ? null : K.Margin(K.Center(buttons), 0, 6, 0, 0));
        panel.MaxWidth = 440;
        panel.HorizontalAlignment = HorizontalAlignment.Center;
        panel.VerticalAlignment = VerticalAlignment.Center;
        panel.Margin = new Thickness(24);
        return panel;
    }

    private void OpenInBrowser()
    {
        var url = link?.Str("url") ?? "";
        if (!url.StartsWith("https://", StringComparison.OrdinalIgnoreCase) && !url.StartsWith("http://", StringComparison.OrdinalIgnoreCase)) return;
        if (Dialog.Suppress) return;
        try { Process.Start(new ProcessStartInfo(url) { UseShellExecute = true }); }
        catch (Exception e) { ShowError(e); }
    }

    private void AddStorage()
    {
        if (Dialog.Suppress) return;
        StoragesPage.AddStorage(() => Ui.Run(async () =>
        {
            await AppState.RefreshRoot();
            OpenShare();
        }));
    }

    private void Relogin()
    {
        var name = failureDetail.Str("storage", inspected.Str("opened_via"));
        if (name.Length > 0 && name != "anonymous") StoragesPage.OpenByName(name, true);
        else SettingsWindow.Open("storages");
    }

    // ================= 目录树 =================

    /// <summary>行与表头共用的列：缩进与展开、勾选、图标、名称、大小、修改时间</summary>
    private static Grid ColumnsGrid()
    {
        var g = new Grid();
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(26) });
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(24) });
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(90) });
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(150) });
        return g;
    }

    private void RenderRows()
    {
        if (tree == null) return;
        rows.Children.Clear();
        checks.Clear();
        if (tree.Root.Children.Count == 0 && !tree.Root.HasMore)
        {
            rows.Children.Add(K.Margin(K.Center(K.Text(L.T("shareopen.empty"), 12.5, TK.Text3)), 0, 40, 0, 0));
            return;
        }
        AddChildren(tree.Root);
    }

    private void AddChildren(ShareNode dir)
    {
        foreach (var c in dir.Children)
        {
            rows.Children.Add(Row(c));
            if (c.IsDir && c.Expanded) AddChildren(c);
        }
        var depth = dir.Depth + 1;
        if (dir.Loading) rows.Children.Add(Note(depth, K.Row(8, K.Spin(12), K.Text(L.T("shareopen.loading_dir"), 12, TK.Text3))));
        else if (dir.Error != null)
        {
            var d = dir;
            rows.Children.Add(Note(depth, K.Row(8, K.Icon("error", 13, TK.Danger), K.Text(dir.Error, 12, TK.Danger), K.Link(L.T("common.retry"), () => LoadPage(d, d.HasMore ? d.NextCursor : "")))));
        }
        else if (dir.HasMore)
        {
            var d = dir;
            rows.Children.Add(Note(depth, K.Link(L.T("shareopen.load_more"), () => LoadPage(d, d.NextCursor))));
        }
        else if (dir.Loaded && dir.Children.Count == 0 && dir != tree!.Root) rows.Children.Add(Note(depth, K.Text(L.T("shareopen.empty_dir"), 12, TK.Text3)));
    }

    private static FrameworkElement Note(int depth, FrameworkElement inner)
    {
        inner.VerticalAlignment = VerticalAlignment.Center;
        return new Border { Height = 30, Padding = new Thickness(12 + 20 * Math.Max(0, depth) + 22 + 26, 0, 12, 0), Child = inner };
    }

    private FrameworkElement Row(ShareNode n)
    {
        var g = ColumnsGrid();
        var indent = 20 * Math.Max(0, n.Depth);
        FrameworkElement chev;
        if (n.IsDir)
        {
            var b = K.IconButton(n.Expanded ? "chevron-down" : "chevron-right", n.Name, () => Toggle(n), 10, 20);
            b.Margin = new Thickness(indent, 0, 2, 0);
            chev = b;
        }
        else chev = new Border { Width = 22, Margin = new Thickness(indent, 0, 0, 0) };
        chev.VerticalAlignment = VerticalAlignment.Center;
        g.Children.Add(chev);
        var cb = new CheckBox { VerticalAlignment = VerticalAlignment.Center, IsChecked = n.Checked };
        cb.Click += (_, _) =>
        {
            if (suppressChecks || tree == null) return;
            tree.SetChecked(n, n.Checked != true);
            SyncChecks();
        };
        checks[n] = cb;
        Grid.SetColumn(cb, 1);
        g.Children.Add(cb);
        FrameworkElement icon;
        if (n.IsDir) icon = K.Icon("folder", 15, TK.Accent);
        else
        {
            var i = K.Icon(Icons.ForFile(n.Name, false), 15);
            i.Foreground = Theme.BrushOf(Colors2.Parse(Browse.KindColor(Browse.FileKind(n.Name, false), Theme.Dark)));
            icon = i;
        }
        icon.VerticalAlignment = VerticalAlignment.Center;
        Grid.SetColumn(icon, 2);
        g.Children.Add(icon);
        var name = K.Text(n.Name, 12.5, TK.Text);
        name.TextTrimming = TextTrimming.CharacterEllipsis;
        name.VerticalAlignment = VerticalAlignment.Center;
        K.Tip(name, n.Path);
        Grid.SetColumn(name, 3);
        g.Children.Add(name);
        var size = K.Text(n.Size >= 0 ? Fmt.Bytes(n.Size) : "—", 12, TK.Text2);
        size.HorizontalAlignment = HorizontalAlignment.Right;
        size.VerticalAlignment = VerticalAlignment.Center;
        System.Windows.Documents.Typography.SetNumeralAlignment(size, FontNumeralAlignment.Tabular);
        Grid.SetColumn(size, 4);
        g.Children.Add(size);
        var mod = K.Text(Fmt.Time(n.ModTime) is { } t ? Fmt.Date(t) : "", 12, TK.Text3);
        mod.VerticalAlignment = VerticalAlignment.Center;
        mod.Margin = new Thickness(16, 0, 0, 0);
        mod.TextTrimming = TextTrimming.CharacterEllipsis;
        Grid.SetColumn(mod, 5);
        g.Children.Add(mod);
        // 点文件行勾选，点目录行展开 / 收起（目录用复选框勾选）
        var row = new Btn { Height = 30, Padding = new Thickness(12, 0, 12, 0), Child = g, CornerRadius = new CornerRadius(0), Cursor = Cursors.Arrow };
        row.Click += () =>
        {
            if (tree == null) return;
            if (n.IsDir)
            {
                Toggle(n);
                return;
            }
            tree.SetChecked(n, n.Checked != true);
            SyncChecks();
        };
        return row;
    }

    /// <summary>把树的勾选同步到复选框，更新全选与已选汇总、按钮可用</summary>
    private void SyncChecks()
    {
        if (tree == null) return;
        suppressChecks = true;
        try
        {
            foreach (var kv in checks) kv.Value.IsChecked = kv.Key.Checked;
            selectAll.IsChecked = tree.Root.Checked;
        }
        finally { suppressChecks = false; }
        var s = tree.Selection();
        summary.Text = SelectionText(s);
        UpdateTarget();
    }

    public static string SelectionText(ShareSelection s)
    {
        if (s.Empty) return L.T("shareopen.none_selected");
        if (s.Size == 0 && !s.SizeExact && s.Dirs > 0) return L.T("shareopen.selected_dirs", "n", Fmt.N(s.Count), "d", Fmt.N(s.Dirs));
        return L.T(s.SizeExact ? "shareopen.selected" : "shareopen.selected_atleast", "n", Fmt.N(s.Count), "size", Fmt.Bytes(s.Size));
    }

    // ================= 目标位置 =================

    private void RenderTarget()
    {
        if (canSaveTo.Count == 0)
        {
            // 匿名打开、没有同网盘的可写存储：只能浏览
            var p = ProviderName;
            var add = K.Button(L.T("shareopen.add_storage"), AddStorage, "add", BtnKind.Secondary);
            var box = K.Box(K.Row(12, K.Top(K.Icon("warning", 16, TK.Warning)),
                K.Grow(K.Col(3, K.Text(L.T("shareopen.no_target", "provider", p), 12.5, TK.Text, FontWeights.SemiBold), K.Text(L.T("shareopen.no_target_detail", "provider", p), 12, TK.Text2, wrap: true))), add),
                TK.WarningSoft, 10, null, new Thickness(14, 10, 12, 10));
            targetHost.Child = box;
            targetHost.Visibility = Visibility.Visible;
            saveBtn.IsEnabled = false;
            return;
        }
        if (ShareText.StorageOf(targetField.Text.Trim()).Length == 0) targetField.Text = ShareText.DefaultTarget(canSaveTo, Prefs.ShareDir);
        var vc = K.Combo(canSaveTo.Select(x => (x, x)), viaCombo != null && canSaveTo.Contains(K.ComboValue(viaCombo)) ? K.ComboValue(viaCombo) : canSaveTo[0], null, 160);
        viaCombo = vc;
        viaHost.Child = vc;
        targetHost.Child = (UIElement)targetHost.Tag;
        targetHost.Visibility = Visibility.Visible;
        UpdateTarget();
    }

    public void SetTarget(string path) => targetField.Text = path;

    private void ChooseTarget()
    {
        if (RemotePicker.Pick(L.T("shareopen.choose_target"), targetField.Text.Trim().Length > 0 ? targetField.Text.Trim() : "/", L.T("common.choose")) is { } p)
            targetField.Text = p;
    }

    private string TargetDriver(string storage) =>
        AppState.RootEntries.FirstOrDefault(e => e.Str("kind") == "storage" && e.Str("name") == storage)?.Str("driver") ?? "";

    private bool Cross
    {
        get
        {
            var t = targetField.Text.Trim();
            return ShareText.IsCross(t, Provider, TargetDriver(ShareText.StorageOf(t)), canSaveTo);
        }
    }

    private void UpdateTarget()
    {
        if (tree == null || state != ShareState.Ready || canSaveTo.Count == 0)
        {
            saveBtn.IsEnabled = false;
            return;
        }
        var s = tree.Selection();
        var cross = Cross;
        if (cross)
        {
            var size = s.Size > 0 ? Fmt.Bytes(s.Size) : "";
            var msg = size.Length > 0 && s.SizeExact ? L.T("shareopen.cross", "provider", ProviderName, "size", size) : L.T("shareopen.cross_unknown", "provider", ProviderName);
            crossHost.Child = K.Box(K.Row(10, K.Top(K.Margin(K.Icon("info", 14, TK.Warning), 0, 1, 0, 0)), K.Grow(K.Text(msg, 12, TK.Text, wrap: true))), TK.WarningSoft, 10, null, new Thickness(12, 8, 12, 8));
            crossHost.Visibility = Visibility.Visible;
            viaRow.Visibility = Visibility.Visible;
        }
        else
        {
            crossHost.Visibility = Visibility.Collapsed;
            viaRow.Visibility = Visibility.Collapsed;
        }
        saveBtn.IsEnabled = !saving && !s.Empty && ShareText.StorageOf(targetField.Text.Trim()).Length > 0;
    }

    // ================= 转存 =================

    private void Save()
    {
        if (tree == null || saving || link == null) return;
        var target = targetField.Text.Trim().TrimEnd('/');
        if (!target.StartsWith("/", StringComparison.Ordinal) || ShareText.StorageOf(target).Length == 0)
        {
            ShowError(L.T("shareopen.target_invalid"));
            return;
        }
        var t = tree;
        var cross = Cross;
        var viaName = cross && viaCombo != null ? K.ComboValue(viaCombo) : "";
        saving = true;
        saveBtn.IsEnabled = false;
        ClearError();
        Ui.Run(async () =>
        {
            try
            {
                // 部分选中但后续页还没加载的目录：先把剩下的页取完（这些页里的条目都算选中）
                for (var guard = 0; guard < 200; guard++)
                {
                    var rest = t.Selection().NeedsRest;
                    if (rest.Count == 0) break;
                    foreach (var d in rest) await FetchPage(t, d, d.NextCursor);
                }
                var s = t.Selection();
                if (s.Empty)
                {
                    ShowError(L.T("shareopen.select_something"));
                    return;
                }
                var b = RequestBody();
                if (s.All) b["all"] = true;
                else b["paths"] = Json.A(s.Paths);
                b["target"] = target;
                b["conflict"] = K.ComboValue(conflict);
                if (viaName.Length > 0) b["via_storage"] = viaName;
                var r = await Source.Save(b);
                var st = ShareText.StorageOf(target);
                Prefs.SetShareDir(st, ShareText.InsideStorage(target));
                if (r.Obj("task") is { } task && task.Str("id").Length > 0)
                {
                    AppState.Running[task.Str("id")] = task;
                    AppState.Changed.Notify();
                }
                saving = false;
                Accept();
                Toast.Success(L.T("shareopen.started", "n", Fmt.N(s.Count)));
                MainWindow.Instance?.ShowDock();
            }
            catch (Exception e)
            {
                var err = e as ApiError ?? e.InnerException as ApiError;
                var st = err != null ? ShareText.StateFor(err.Code, PasswordGiven, err.Status) : ShareState.Failed;
                if (st is ShareState.NeedPassword or ShareState.WrongPassword or ShareState.Unavailable or ShareState.Verification)
                {
                    failure = Errors.Text(e);
                    failureDetail = err?.Detail ?? new JObj();
                    ShowState(st);
                }
                else ShowError(e);
            }
            finally
            {
                saving = false;
                if (IsLoaded || Dialog.Suppress) UpdateTarget();
            }
        });
    }

    // ================= 自测 =================

    /// <summary>自测：按名称展开一级目录（固定数据同步返回）</summary>
    public void ExpandForTest(string name)
    {
        var n = tree?.Root.Children.FirstOrDefault(c => c.Name == name);
        if (n != null && !n.Expanded) Toggle(n);
    }

    public void CheckForTest(string path, bool value)
    {
        var n = tree?.Find(path);
        if (n == null || tree == null) return;
        tree.SetChecked(n, value);
        SyncChecks();
    }

    public void ShowFailureForTest(Exception e) => ShowFailure(e);
}
