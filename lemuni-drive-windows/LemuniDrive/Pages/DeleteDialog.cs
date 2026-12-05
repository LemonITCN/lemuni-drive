using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Media;
using System.Windows.Shapes;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>
/// 删除确认框（docs/spec.md §8.3「删除确认」）：「移到回收站」（默认）、「彻底删除」（危险色）、「取消」。
/// 回收站关闭时只有「彻底删除」；没有 purge 权限时没有「彻底删除」。
/// 有 LemuniDrive 模拟回收站的条目时，「移到回收站」说明旁有说明图标 i：悬停显示说明，点击在下方展开 / 收起同一段说明。
/// 显示方案由 Core/DeleteLogic.cs 的 DeletePlan 算出（有单元测试）。
/// </summary>
internal static class DeleteDialog
{
    public enum Choice { Cancel, Trash, Purge }

    /// <summary>自测：打开时就展开 i 的说明（离屏渲染画不出悬停提示）</summary>
    public static bool ExpandNoteForTest;

    /// <param name="items">要删除的条目（取 name 作标题）</param>
    /// <param name="info">/fs/delete-info 的返回；调用失败时传 null，按未知处理</param>
    /// <param name="preferPurge">Shift+Delete 打开：默认焦点放在「彻底删除」上</param>
    public static Choice Ask(IList<JObj> items, JObj? info, bool preferPurge)
    {
        var plan = DeletePlan.From(info);
        var title = items.Count == 1 ? L.T("files.delete_one", "name", items[0].Str("name")) : L.T("files.delete_many", "n", items.Count);
        var d = new Dialog(title, 460);
        var result = Choice.Cancel;
        var body = new Flex { Horizontal = false, Spacing = 8 };
        Btn? trashBtn = null, purgeBtn = null;

        if (plan.Nothing)
        {
            body.Children.Add(K.Text(L.T("files.delete_nothing"), 12.5, TK.Text2, wrap: true));
        }
        else if (!plan.CanTrash)
        {
            body.Children.Add(K.Text(L.T("files.delete_off_detail"), 12.5, TK.Text2, wrap: true));
        }
        else
        {
            var trashText = K.Text(plan.Days > 0 ? L.T("files.delete_trash_detail", "days", plan.Days) : L.T("files.delete_trash_detail_nodays"), 12.5, TK.Text2, wrap: true);
            if (plan.Emulated)
            {
                var noteText = EmulatedNote(plan);
                var note = K.Box(K.Text(noteText, 12, TK.Text2, wrap: true), TK.BgAlt, 6, TK.Border, new Thickness(12, 9, 12, 10));
                note.Visibility = ExpandNoteForTest ? Visibility.Visible : Visibility.Collapsed;
                var info2 = InfoButton(noteText, () => note.Visibility = note.Visibility == Visibility.Visible ? Visibility.Collapsed : Visibility.Visible);
                trashText.MaxWidth = 390;
                trashText.TextWrapping = TextWrapping.Wrap;
                // 文字与 i 挨着（i 跟在说明末尾，不推到最右边）
                var row = new WrapPanel { Orientation = Orientation.Horizontal };
                row.Children.Add(trashText);
                row.Children.Add(K.Margin(info2, 4, 0, 0, 0));
                body.Children.Add(row);
                body.Children.Add(note);
            }
            else body.Children.Add(trashText);
            if (plan.CanPurge) body.Children.Add(K.Text(L.T("files.delete_purge_detail"), 12.5, TK.Text2, wrap: true));
        }
        d.SetBody(body);

        // 按钮顺序同其他对话框：取消、次要、主要（最右）
        d.AddButton(L.T("common.cancel"), d.Cancel);
        if (plan.CanPurge)
            purgeBtn = d.AddButton(L.T("files.delete_purge"), () => { result = Choice.Purge; d.Accept(); }, BtnKind.Danger);
        if (plan.CanTrash && !plan.Nothing)
            trashBtn = d.AddButton(L.T("files.delete_trash"), () => { result = Choice.Trash; d.Accept(); }, BtnKind.Primary);
        var focus = preferPurge && purgeBtn != null ? purgeBtn : trashBtn ?? purgeBtn;
        d.Loaded += (_, _) => focus?.Focus();
        d.ShowModal();
        return result;
    }

    /// <summary>i 的说明文字：mixed 时点名是哪些存储（最多 3 个）</summary>
    private static string EmulatedNote(DeletePlan plan)
    {
        var days = plan.Days > 0 ? plan.Days : 30;
        if (plan.EmulatedStorages.Count == 0) return L.T("files.delete_emulated_info", "days", days);
        var sep = L.T("files.delete_names_sep");
        var names = string.Join(sep, plan.EmulatedStorages.Select(n => L.IsZh ? "「" + n + "」" : "“" + n + "”"));
        if (plan.NamesTruncated) names = L.T("files.delete_names_more", "names", names, "n", plan.EmulatedStorageCount);
        return L.T("files.delete_emulated_info_some", "names", names, "days", days);
    }

    /// <summary>说明图标 i（矢量绘制：圆环 + 点 + 竖线），悬停显示说明，点击 / Enter / 空格展开或收起</summary>
    private static FrameworkElement InfoButton(string text, Action toggle)
    {
        var ring = new Ellipse { Width = 13, Height = 13, StrokeThickness = 1.2 };
        var dot = new Ellipse { Width = 1.9, Height = 1.9, Margin = new Thickness(5.55, 3.3, 0, 0), HorizontalAlignment = HorizontalAlignment.Left, VerticalAlignment = VerticalAlignment.Top };
        var stem = new Path
        {
            Data = Geometry.Parse("M6.5,6.2 L6.5,9.9"), StrokeThickness = 1.3, StrokeStartLineCap = PenLineCap.Round, StrokeEndLineCap = PenLineCap.Round,
            HorizontalAlignment = HorizontalAlignment.Left, VerticalAlignment = VerticalAlignment.Top,
        };
        var glyph = new Grid { Width = 13, Height = 13, SnapsToDevicePixels = false };
        glyph.Children.Add(ring);
        glyph.Children.Add(dot);
        glyph.Children.Add(stem);
        void Paint(string key)
        {
            ring.SetResourceReference(Shape.StrokeProperty, key);
            dot.SetResourceReference(Shape.FillProperty, key);
            stem.SetResourceReference(Shape.StrokeProperty, key);
        }
        Paint(TK.Text3);
        var host = new Border
        {
            Child = glyph, Background = Brushes.Transparent, Padding = new Thickness(2), Cursor = Cursors.Hand, CornerRadius = new CornerRadius(4),
            VerticalAlignment = VerticalAlignment.Center, Focusable = true, FocusVisualStyle = Styles.FocusVisual,
        };
        host.ToolTip = new TextBlock { Text = text, TextWrapping = TextWrapping.Wrap, MaxWidth = 380 };
        ToolTipService.SetInitialShowDelay(host, 300);
        ToolTipService.SetShowDuration(host, 60000);
        AutomationProperties2.SetName(host, L.T("files.delete_emulated_label"));
        host.MouseEnter += (_, _) => Paint(TK.Accent);
        host.MouseLeave += (_, _) => Paint(TK.Text3);
        host.MouseLeftButtonUp += (_, e) =>
        {
            e.Handled = true;
            toggle();
        };
        host.KeyDown += (_, e) =>
        {
            if (e.Key is Key.Enter or Key.Space)
            {
                e.Handled = true;
                toggle();
            }
        };
        return host;
    }
}
