using System.IO;
using System.Windows;
using System.Windows.Controls;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>访问链接接口（docs/spec.md §8.5 第 2 条）；自测换成固定数据</summary>
internal interface IPublicLinkSource
{
    Task<JObj> Info(string path);
    Task<JObj> Create(JObj body);
}

internal sealed class ApiPublicLinkSource : IPublicLinkSource
{
    public Task<JObj> Info(string path) => AppState.Api.Post("/fs/public-link/info", Json.O("path", path), null, 60000);
    public Task<JObj> Create(JObj body) => AppState.Api.Post("/fs/public-link", body, null, 60000);
}

/// <summary>
/// 生成与导出对话框共用的选项（docs/spec.md §8.5 第 4 条）：域名（「类别名 · 主机」，说明进「i」）、链接类型（带签名 / 不带签名，
/// 域名不能签名时置灰并说明）、有效期（常用档位 + 自定义，按上限过滤，记住上次选择）、下载时作为附件（带签名时可用）。
/// </summary>
internal sealed class LinkOptionsForm
{
    public readonly Flex View = K.Col(0);
    public event Action? Changed;

    private readonly List<JObj> domains;
    private readonly long max;
    private readonly ComboBox domainBox;
    private readonly Border domainNote = new() { VerticalAlignment = VerticalAlignment.Center };
    private readonly Segmented type;
    private readonly Border typeNote = new() { VerticalAlignment = VerticalAlignment.Center };
    private readonly ComboBox expiryBox;
    private readonly Field customNumber;
    private readonly ComboBox customUnit;
    private readonly FrameworkElement customHost;
    private readonly Grid expiryRow;
    private readonly CheckBox download;
    private readonly bool defaultSigned;
    private bool typeTouched;

    public LinkOptionsForm(JObj info)
    {
        domains = info.ArrOrEmpty("domains").Objs().ToList();
        max = info.Long("max_expires_seconds");
        var def = LinkLogic.DefaultDomain(info);
        domainBox = K.Combo(domains.Select(d => (d.Str("host"), DomainLabel(d))), def?.Str("host") ?? "", _ => DomainChanged(), 300);
        defaultSigned = LinkLogic.DefaultSigned(LinkLogic.PublicOf(info), true);
        type = new Segmented(new[] { ("signed", L.T("link.signed")), ("unsigned", L.T("link.unsigned")) },
            LinkLogic.DefaultSigned(LinkLogic.PublicOf(info), def?.Bool("signable") ?? false) ? "signed" : "unsigned");
        type.Changed += _ =>
        {
            typeTouched = true;
            UpdateSigned();
            Changed?.Invoke();
        };

        var choice = LinkLogic.Initial(Prefs.LinkExpiry, max);
        var opts = LinkLogic.AllowedPresets(max).Select(s => (s.ToString(System.Globalization.CultureInfo.InvariantCulture), L.T(LinkLogic.PresetKey(s)))).ToList();
        opts.Add(("custom", L.T("link.exp_custom")));
        expiryBox = K.Combo(opts, choice.Custom ? "custom" : choice.Preset.ToString(System.Globalization.CultureInfo.InvariantCulture), _ =>
        {
            UpdateCustom();
            Changed?.Invoke();
        }, 140);
        customNumber = new Field(choice.Custom ? choice.Number : "", "");
        customNumber.Width = 72;
        customNumber.Changed += _ => Changed?.Invoke();
        customUnit = K.Combo(new[] { ("m", L.T("link.unit_m")), ("h", L.T("link.unit_h")), ("d", L.T("link.unit_d")) }, choice.Custom ? choice.Unit : "h", _ => Changed?.Invoke(), 90);
        customHost = K.Row(6, customNumber, customUnit);
        var maxInfo = max > 0 ? L.T("link.max_info", "max", MaxText(max)) : null;
        expiryRow = K.FormRow(L.T("link.expiry"), K.Row(8, expiryBox, customHost), maxInfo, 100);
        download = K.Check(L.T("link.download"), false, _ => Changed?.Invoke());

        View.Children.Add(K.FormRow(L.T("link.domain"), K.Row(6, K.Grow(domainBox), domainNote), null, 100));
        View.Children.Add(K.FormRow(L.T("link.type"), K.Row(6, type, typeNote), null, 100));
        View.Children.Add(expiryRow);
        View.Children.Add(K.FormRow("", K.Row(4, download, K.Info(L.T("link.download_info"))), null, 100));
        DomainChanged();
        UpdateCustom();
    }

    public static string DomainLabel(JObj d)
    {
        var key = LinkLogic.KindKey(d.Str("kind"));
        var kind = key.Length > 0 ? L.T(key) : d.Str("kind");
        return kind + " · " + d.Str("host");
    }

    public static string MaxText(long seconds)
    {
        var (n, u) = LinkLogic.Human(seconds);
        return L.T("link.n_" + u, "n", n);
    }

    public JObj? Domain => domains.FirstOrDefault(d => d.Str("host") == K.ComboValue(domainBox));

    /// <summary>自测：选域名</summary>
    public void SetDomainForTest(string host)
    {
        foreach (var it in domainBox.Items.OfType<ComboBoxItem>())
            if (it.Tag as string == host) domainBox.SelectedItem = it;
    }

    /// <summary>自测：选链接类型（像用户点了分段控件）</summary>
    public void SetSignedForTest(bool signed)
    {
        typeTouched = true;
        type.Value = signed ? "signed" : "unsigned";
        UpdateSigned();
    }

    /// <summary>自测：选有效期（档位秒数或 "custom"）与自定义数值</summary>
    public void SetExpiryForTest(string value, string number = "", string unit = "m")
    {
        foreach (var it in expiryBox.Items.OfType<ComboBoxItem>())
            if (it.Tag as string == value) expiryBox.SelectedItem = it;
        customNumber.Text = number;
        foreach (var it in customUnit.Items.OfType<ComboBoxItem>())
            if (it.Tag as string == unit) customUnit.SelectedItem = it;
        UpdateCustom();
    }
    public bool Signed => type.Value == "signed";

    private void DomainChanged()
    {
        var d = Domain;
        domainNote.Child = d == null ? null : K.Info(L.Bi(d, "note", "note_en"));
        var signable = d?.Bool("signable") ?? false;
        type.SetEnabled("signed", signable, L.T("link.not_signable"));
        typeNote.Child = signable ? null : K.Info(L.T("link.not_signable"));
        // 不能签名的域名只能不带签名；用户还没自己选过类型时，换回能签名的域名恢复默认（公共读不带签名，其余带签名）
        if (!signable) type.Value = "unsigned";
        else if (!typeTouched) type.Value = defaultSigned ? "signed" : "unsigned";
        UpdateSigned();
        Changed?.Invoke();
    }

    private void UpdateSigned()
    {
        expiryRow.Visibility = Signed ? Visibility.Visible : Visibility.Collapsed;
        download.IsEnabled = Signed;
    }

    private void UpdateCustom() => customHost.Visibility = K.ComboValue(expiryBox) == "custom" ? Visibility.Visible : Visibility.Collapsed;

    private LinkLogic.Choice Choice() => K.ComboValue(expiryBox) == "custom"
        ? new LinkLogic.Choice(0, customNumber.Text.Trim(), K.ComboValue(customUnit))
        : new LinkLogic.Choice(long.TryParse(K.ComboValue(expiryBox), out var s) ? s : LinkLogic.DefaultExpiry);

    /// <summary>校验有效期；不对时返回给人看的原因</summary>
    public string? Validate()
    {
        if (Domain == null) return L.T("link.no_domain");
        if (!Signed) return null;
        return LinkLogic.Validate(Choice().Seconds, max) switch
        {
            "too_long" => L.T("link.too_long", "max", MaxText(max)),
            "invalid" => L.T("link.invalid_expiry"),
            _ => null,
        };
    }

    /// <summary>记住这次的有效期（本机偏好）</summary>
    public void Remember()
    {
        if (Signed) Prefs.LinkExpiry = Choice().ToString();
    }

    /// <summary>请求体：{path, domain, signed, expires_seconds, download}</summary>
    public JObj Body(string path)
    {
        var b = Json.O("path", path, "domain", Domain?.Str("host") ?? "", "signed", Signed);
        if (Signed)
        {
            b["expires_seconds"] = Choice().Seconds;
            b["download"] = download.IsChecked == true;
        }
        return b;
    }
}

/// <summary>对话框顶部：图标 + 名称 + 权限标签（公共读 / 私有读 / 权限未知，未知时「i」说明原因）</summary>
internal static class LinkHeader
{
    public static FrameworkElement Make(JObj entry, JObj? info)
    {
        var dir = entry.Bool("is_dir");
        var name = K.Text(entry.Str("name"), 13, TK.Text, FontWeights.SemiBold);
        name.TextTrimming = TextTrimming.CharacterEllipsis;
        FrameworkElement? badge = null;
        FrameworkElement? note = null;
        if (info != null)
        {
            var pub = LinkLogic.PublicOf(info);
            badge = pub switch
            {
                true => K.Badge(L.T("link.public"), TK.Success, TK.SuccessSoft, 11),
                false => K.Badge(L.T("link.private"), TK.Text2, TK.Hover, 11),
                _ => K.Badge(L.T("link.unknown"), TK.Warning, TK.WarningSoft, 11),
            };
            note = pub == null ? K.Info(L.T("link.unknown_info")) : dir ? K.Info(L.T("link.public_info_dir")) : null;
        }
        var row = K.Row(8, K.Icon(Icons.ForFile(entry.Str("name"), dir), 16, dir ? TK.Warning : TK.Text2), K.Grow(name), badge, note);
        row.Margin = new Thickness(0, 4, 0, 14);
        K.Tip(name, entry.Str("path"));
        return row;
    }

    /// <summary>底部的 warnings（小号提示文字）</summary>
    public static FrameworkElement? Warnings(JObj info)
    {
        var list = L.IsZh || info.Strs("warnings_en").Count == 0 ? info.Strs("warnings") : info.Strs("warnings_en");
        if (list.Count == 0) return null;
        var col = K.Col(3, list.Select(w => (UIElement?)K.Row(6, K.Top(K.Margin(K.Icon("info", 11, TK.Text3), 0, 2, 0, 0)), K.Grow(K.Faint(w, 11, wrap: true)))));
        col.Margin = new Thickness(0, 6, 0, 0);
        return col;
    }
}

/// <summary>
/// 「生成访问链接」（docs/spec.md §8.5 第 4 条，仿 COSBrowser「创建临时链接」）：先取 /fs/public-link/info，再按选项 POST /fs/public-link；
/// 生成后在对话框里显示地址（可选中）、过期时间、复制与二维码；不带签名且私有读时在地址上方警告。改了选项要重新生成。
/// </summary>
internal sealed class PublicLinkDialog : Dialog
{
    public static IPublicLinkSource Source = new ApiPublicLinkSource();
    /// <summary>自测：取到信息、画好选项之后调用（例如直接点「生成」）</summary>
    public static Action<PublicLinkDialog>? AfterLoad;

    private readonly JObj entry;
    private readonly Border content = new();
    private LinkOptionsForm? form;
    private JObj? info;
    private readonly Border result = new() { Visibility = Visibility.Collapsed };
    private readonly Btn generate;
    private bool busy;

    public static void Open(JObj entry) => new PublicLinkDialog(entry).ShowModal();

    /// <summary>自测：选项表单（取到信息之后才有）</summary>
    public LinkOptionsForm? Form => form;

    private PublicLinkDialog(JObj entry) : base(L.T("link.create_title"), 560)
    {
        this.entry = entry;
        content.Child = K.Col(0, LinkHeader.Make(entry, null), K.Row(8, K.Spin(14), K.Muted(L.T("link.loading"))));
        SetBody(content);
        AddButton(L.T("common.close"), Cancel);
        generate = AddButton(L.T("link.generate"), Generate, BtnKind.Primary);
        generate.IsEnabled = false;
        Loaded += (_, _) => Ui.Run(Load);
    }

    private async Task Load()
    {
        if (info != null) return;
        try { info = await Source.Info(entry.Str("path")); }
        catch (Exception e)
        {
            content.Child = K.Col(0, LinkHeader.Make(entry, null), K.Error(Errors.Text(e)));
            return;
        }
        form = new LinkOptionsForm(info);
        form.Changed += () =>
        {
            // 改了选项：旧地址不再对应当前选项，收起，重新点「生成」
            result.Visibility = Visibility.Collapsed;
            ClearError();
        };
        content.Child = K.Col(0, LinkHeader.Make(entry, info), form.View, result, LinkHeader.Warnings(info));
        generate.IsEnabled = form.Domain != null;
        if (form.Domain == null) ShowError(L.T("link.no_domain"));
        AfterLoad?.Invoke(this);
    }

    public void Generate()
    {
        if (form == null || busy) return;
        ClearError();
        var err = form.Validate();
        if (err != null)
        {
            ShowError(err);
            return;
        }
        busy = true;
        generate.IsEnabled = false;
        var spin = K.Spin(14);
        result.Child = K.Row(8, spin, K.Muted(L.T("link.generating")));
        result.Visibility = Visibility.Visible;
        var body = form.Body(entry.Str("path"));
        Ui.Run(async () =>
        {
            try
            {
                var r = await Source.Create(body);
                form.Remember();
                ShowResult(r);
            }
            catch (Exception e)
            {
                result.Visibility = Visibility.Collapsed;
                ShowError(e);
            }
            finally
            {
                busy = false;
                generate.IsEnabled = true;
            }
        });
    }

    private void ShowResult(JObj r)
    {
        var url = r.Str("url");
        var box = K.Selectable(url, 12, TK.Text, mono: true);
        box.MaxHeight = 96;
        var col = K.Col(8);
        if (!r.Bool("signed") && r["public"] is false)
            col.Children.Add(K.Box(K.Row(8, K.Top(K.Margin(K.Icon("warning", 13, TK.Warning), 0, 1, 0, 0)), K.Grow(K.Text(L.T("link.private_warning"), 12, TK.Text, wrap: true))),
                TK.WarningSoft, 8, null, new Thickness(10, 7, 10, 7)));
        col.Children.Add(K.Box(box, TK.Input, 8, TK.Border, new Thickness(4, 2, 4, 2), new Thickness(1)));
        var expires = r.Bool("signed") ? Fmt.Time(r["expires"]) : null;
        var copy = K.Button(L.T("link.copy"), () =>
        {
            if (Clipboard2.SetText(url)) Toast.Success(L.T("link.copied"));
        }, "copy");
        col.Children.Add(K.Row(8, expires != null ? K.Muted(L.T("link.expires_at", "t", expires.Value.ToString("yyyy-MM-dd HH:mm", System.Globalization.CultureInfo.InvariantCulture)), 12) : null, K.Spacer(), copy));
        FrameworkElement? qr = null;
        try { qr = LoginDialog.QrView(QrCode.EncodeText(url), 132); }
        catch (Exception e) { Log.Info("访问链接太长，不画二维码：" + e.Message); }
        if (qr != null) K.Tip(qr, L.T("link.qr_info"));
        var row = K.Row(14, K.Top(K.Grow(col)), qr == null ? null : K.Top(qr));
        row.Margin = new Thickness(0, 4, 0, 6);
        result.Child = K.Col(0, K.HLine(), K.Margin(row, 0, 12, 0, 0));
        result.Visibility = Visibility.Visible;
    }
}

/// <summary>
/// 「导出访问链接」（docs/spec.md §8.5 第 4 条）：域名、链接类型、有效期同「生成」，加格式（文本 / CSV）与「包括子文件夹」；
/// 点「导出」后选保存位置，POST /fs/public-link/export 流式写进文件；响应头 X-Lemuni-Truncated / X-Lemuni-Count 提示截断与数量。
/// </summary>
internal sealed class ExportLinksDialog : Dialog
{
    /// <summary>自测：取到信息之后调用</summary>
    public static Action<ExportLinksDialog>? AfterLoad;

    private readonly JObj entry;
    private readonly Border content = new();
    private LinkOptionsForm? form;
    private Segmented? format;
    private CheckBox? recursive;
    private readonly Btn export;
    private readonly Border status = new();
    private bool busy;
    private CancellationTokenSource? cts;

    public static void Open(JObj entry) => new ExportLinksDialog(entry).ShowModal();

    public LinkOptionsForm? Form => form;

    private ExportLinksDialog(JObj entry) : base(L.T("link.export_title"), 560)
    {
        this.entry = entry;
        content.Child = K.Col(0, LinkHeader.Make(entry, null), K.Row(8, K.Spin(14), K.Muted(L.T("link.loading"))));
        SetBody(content);
        AddButton(L.T("common.close"), Cancel);
        export = AddButton(L.T("link.export"), Export, BtnKind.Primary, "export");
        export.IsEnabled = false;
        Loaded += (_, _) => Ui.Run(Load);
        Closed += (_, _) => cts?.Cancel();
    }

    private async Task Load()
    {
        if (form != null) return;
        JObj info;
        try { info = await PublicLinkDialog.Source.Info(entry.Str("path")); }
        catch (Exception e)
        {
            content.Child = K.Col(0, LinkHeader.Make(entry, null), K.Error(Errors.Text(e)));
            return;
        }
        form = new LinkOptionsForm(info);
        form.Changed += ClearError;
        format = new Segmented(new[] { ("txt", L.T("link.format_txt")), ("csv", L.T("link.format_csv")) }, "txt");
        recursive = K.Check(L.T("link.recursive"), true);
        var formatRow = K.FormRow(L.T("link.format"), K.Row(6, format, K.Info(L.T("link.format_info"))), null, 100);
        var recursiveRow = K.FormRow("", K.Left(recursive), null, 100);
        content.Child = K.Col(0, LinkHeader.Make(entry, info), form.View, formatRow, recursiveRow, status, LinkHeader.Warnings(info));
        export.IsEnabled = form.Domain != null;
        if (form.Domain == null) ShowError(L.T("link.no_domain"));
        AfterLoad?.Invoke(this);
    }

    /// <summary>自测：切换格式</summary>
    public void SetFormatForTest(string f)
    {
        if (format != null) format.Value = f;
    }

    /// <summary>自测：显示导出结果（截断提示）</summary>
    public void ShowDoneForTest(long count, bool truncated, string file) => ShowDone(count, truncated, file);

    protected override bool CanCancel()
    {
        if (busy) cts?.Cancel();
        return true;
    }

    private void Export()
    {
        if (form == null || format == null || busy) return;
        ClearError();
        var err = form.Validate();
        if (err != null)
        {
            ShowError(err);
            return;
        }
        var fmt = format.Value;
        var file = LocalDialogs.SaveFile(L.T("link.export_title"), LinkLogic.ExportFileName(entry.Str("path"), fmt),
            fmt == "csv" ? "CSV|*.csv" : (L.IsZh ? "文本文件" : "Text files") + "|*.txt");
        if (file == null) return;
        var body = form.Body(entry.Str("path"));
        body["format"] = fmt;
        body["recursive"] = recursive?.IsChecked != false;
        busy = true;
        export.IsEnabled = false;
        status.Child = K.Margin(K.Row(8, K.Spin(14), K.Muted(L.T("link.exporting"))), 0, 2, 0, 8);
        cts = new CancellationTokenSource();
        var ct = cts.Token;
        Ui.Run(async () =>
        {
            var tmp = file + ".part";
            var started = false;
            try
            {
                var api = AppState.Api;
                using var resp = await PipeHttp.SendAsync("POST", api.Target("/fs/public-link/export"), new[] { new KeyValuePair<string, string>("Accept", "*/*") },
                    HttpBody.Json(body), 600000, ct);
                if (!resp.Head.Ok)
                {
                    Api.Decode(resp.Head, await resp.ReadAllAsync(ct));
                    return;
                }
                var (truncated, count) = LinkLogic.ExportHeaders(resp.Head.Header);
                started = true;
                using (var fs = new FileStream(tmp, FileMode.Create, FileAccess.Write, FileShare.None, 1 << 16, FileOptions.Asynchronous))
                {
                    var buf = new byte[128 * 1024];
                    while (true)
                    {
                        var n = await resp.Body.ReadAsync(buf, 0, buf.Length, ct);
                        if (n <= 0) break;
                        await fs.WriteAsync(buf, 0, n, ct);
                    }
                }
                if (File.Exists(file)) File.Delete(file);
                File.Move(tmp, file);
                form.Remember();
                ShowDone(count, truncated, file);
            }
            catch (OperationCanceledException) { status.Child = null; }
            catch (Exception e)
            {
                status.Child = null;
                Log.Error("导出访问链接失败：" + e.Message);
                ShowError(started ? L.T("link.export_failed_partial") : Errors.Text(e));
            }
            finally
            {
                try { if (File.Exists(tmp)) File.Delete(tmp); }
                catch { }
                busy = false;
                export.IsEnabled = true;
            }
        });
    }

    private void ShowDone(long count, bool truncated, string file)
    {
        var col = K.Col(6);
        if (truncated)
            col.Children.Add(K.Box(K.Row(8, K.Icon("warning", 13, TK.Warning), K.Grow(K.Text(L.T("link.truncated", "n", Fmt.N(count)), 12, TK.Text, wrap: true))),
                TK.WarningSoft, 8, null, new Thickness(10, 7, 10, 7)));
        var name = K.Text(L.T("link.exported", "n", count >= 0 ? Fmt.N(count) : "—", "file", IOPath.GetFileName(file)), 12, TK.Text2, wrap: true);
        var reveal = K.Button(L.T("transfers.reveal"), () => MainWindow.Reveal(file), "folder-open", BtnKind.Ghost);
        col.Children.Add(K.Row(8, K.Icon("success", 13, TK.Success), K.Grow(name), reveal));
        col.Margin = new Thickness(0, 2, 0, 8);
        status.Child = col;
    }
}
