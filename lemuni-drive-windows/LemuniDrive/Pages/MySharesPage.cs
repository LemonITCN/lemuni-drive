using System.Windows;
using System.Windows.Controls;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>「我的分享」的数据来源（GET /shares、DELETE /shares/{id}?storage=）；自测换成固定数据</summary>
internal interface IMySharesSource
{
    Task<JObj> List();
    Task Cancel(string storage, string id);
}

internal sealed class ApiMySharesSource : IMySharesSource
{
    public Task<JObj> List() => AppState.Api.Get("/shares", null, 60000);
    public Task Cancel(string storage, string id) => AppState.Api.Delete("/shares/" + Api.Encode(id), Api.Q("storage", storage));
}

/// <summary>
/// 我的分享（docs/spec.md §8.5 第 4 条）：列出所有支持分享的存储里的原生分享（GET /shares 返回 {items, errors}）——名称（第一个路径的文件名，
/// 多项时「等 N 项」）、所属存储、创建时间、过期时间（永久显示「永久有效」）、提取码；复制链接（「链接：… 提取码：…」）、取消分享（确认框）。
/// 某个存储列出失败时在列表顶部提示，不影响其他存储。侧栏「活动」分组里，只有存在声明了 share 的存储时才显示入口。
/// </summary>
internal sealed class MySharesPage : Page
{
    public static IMySharesSource Source = new ApiMySharesSource();

    public override string Id => "shares";
    public override string Title => L.T("myshares.title");

    private Table table = null!;
    private readonly Border errorsHost = new();

    protected override void Build()
    {
        table = new Table(new[]
        {
            new Column
            {
                Header = L.T("myshares.col_name"), SortKey = r => MyShares.Name(r).ToLowerInvariant(),
                Cell = r =>
                {
                    var paths = r.Strs("paths");
                    var dir = paths.Count != 1;
                    var name = K.Text(MyShares.Name(r), 12.5);
                    name.TextTrimming = TextTrimming.CharacterEllipsis;
                    return K.Row(8, K.Icon(paths.Count == 1 ? Icons.ForFile(paths[0], false) : "files", 15, dir ? TK.Warning : TK.Text2), K.Grow(name));
                },
            },
            Column.Text(L.T("myshares.col_storage"), r => r.Str("storage"), 140, r => r.Str("storage").ToLowerInvariant(), TK.Text2),
            Column.Text(L.T("myshares.col_created"), r => Fmt.Date(r["created"]), 140, r => Fmt.Time(r["created"]) ?? DateTime.MinValue, TK.Text2),
            Column.Text(L.T("myshares.col_expires"), r => MyShares.Permanent(r) ? L.T("myshares.permanent") : Fmt.Date(r["expires"]), 140,
                r => Fmt.Time(r["expires"]) ?? DateTime.MaxValue, TK.Text2),
            Column.Text(L.T("myshares.col_password"), r => r.Str("password").Length > 0 ? r.Str("password") : "—", 90, null, TK.Text, mono: true),
        });
        table.TipFor = r => string.Join("\n", new[] { r.Str("url") }.Concat(r.Strs("paths")).Where(x => x.Length > 0));
        table.Activated += r => Copy(r);
        table.DeleteRequested += Cancel;
        table.MenuFor = sel => sel.Count == 0 ? Array.Empty<MenuSpec?>() : new MenuSpec?[]
        {
            sel.Count == 1 ? new MenuSpec(L.T("myshares.copy_link"), () => Copy(sel[0]), "copy") : null,
            sel.Count == 1 && sel[0].Strs("paths").Count > 0 ? new MenuSpec(L.T("myshares.show_files"), () => ShowInFiles(sel[0]), "folder-open") : null,
            MenuSpec.Sep,
            new(L.T("myshares.cancel"), () => Cancel(sel), "close", "Delete", Danger: true),
        };
        table.SetEmpty(EmptyState.Make("share", L.T("myshares.empty"), L.T("myshares.empty_detail")));
        var g = new Grid();
        g.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        g.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        g.Children.Add(errorsHost);
        Grid.SetRow(table, 1);
        g.Children.Add(table);
        Content.Child = g;
    }

    public override IEnumerable<UIElement?> Toolbar() => new UIElement?[]
    {
        K.ToolButton(L.T("myshares.copy_link"), "copy", () =>
        {
            if (table.Selected.Count == 1) Copy(table.Selected[0]);
        }),
        K.ToolButton(L.T("myshares.cancel"), "close", () => Cancel(table.Selected)),
        K.IconButton("refresh", L.T("common.refresh"), Reload),
    };

    protected override async Task Load()
    {
        var r = await Source.List();
        var errors = r.ArrOrEmpty("errors").Objs().ToList();
        errorsHost.Child = errors.Count == 0 ? null : ErrorBanner(errors);
        table.SetRows(MyShares.Sorted(r.ArrOrEmpty("items").Objs()));
    }

    /// <summary>某些存储列出失败：顶部一条提示，逐个存储列出原因</summary>
    private static FrameworkElement ErrorBanner(List<JObj> errors)
    {
        var lines = K.Col(2, errors.Select(e => (UIElement?)K.Text(L.T("myshares.error_line", "storage", e.Str("storage"), "message", e.Str("message", e.Str("code"))), 12, TK.Text2, wrap: true)));
        var box = K.Box(K.Row(10, K.Top(K.Margin(K.Icon("warning", 14, TK.Warning), 0, 1, 0, 0)),
            K.Grow(K.Col(4, K.Text(L.T("myshares.errors", "n", errors.Count), 12.5, TK.Text, FontWeights.SemiBold), lines))),
            TK.WarningSoft, 8, null, new Thickness(12, 9, 12, 9));
        box.Margin = new Thickness(16, 10, 16, 8);
        return box;
    }

    private static void Copy(JObj share)
    {
        if (Clipboard2.SetText(MyShares.CopyText(share))) Toast.Success(L.T("myshares.copied"));
    }

    private static void ShowInFiles(JObj share)
    {
        var p = share.Strs("paths").FirstOrDefault();
        if (p == null) return;
        MainWindow.Instance?.Navigate("files", UPath.Parent(p));
    }

    private void Cancel(List<JObj> sel)
    {
        if (sel.Count == 0) return;
        var title = sel.Count == 1 ? L.T("myshares.cancel_title", "name", MyShares.Name(sel[0])) : L.T("myshares.cancel_many_title", "n", sel.Count);
        if (!Dialogs.Confirm(title, L.T("myshares.cancel_detail"), L.T("myshares.cancel"), danger: true)) return;
        var list = sel.ToList();
        Run(async () =>
        {
            foreach (var s in list) await Source.Cancel(s.Str("storage"), s.Str("id"));
            Toast.Success(L.T("myshares.canceled"));
        });
    }
}
