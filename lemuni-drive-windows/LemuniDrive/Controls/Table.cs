using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Media;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>表格列：表头、宽度（0 为占剩余宽度）、单元格、排序键</summary>
internal sealed class Column
{
    public string Header = "";
    public double Width;
    public Func<JObj, UIElement> Cell = _ => new TextBlock();
    public Func<JObj, IComparable>? SortKey;
    public bool Right;

    public static Column Text(string header, Func<JObj, string> text, double width = 0, Func<JObj, IComparable>? sort = null, string fg = TK.Text, bool right = false, bool mono = false) => new()
    {
        Header = header, Width = width, Right = right,
        Cell = r =>
        {
            var t = K.Text(text(r), 12, fg, mono: mono);
            if (right) t.HorizontalAlignment = HorizontalAlignment.Right;
            return t;
        },
        SortKey = sort ?? (r => text(r)),
    };
}

/// <summary>
/// 列表 / 表格（文件、传输、回收站、定时任务、存储等页共用）：表头可点击排序，多选（Ctrl / Shift），全键盘操作，
/// 双击与回车打开，Delete 删除，右键菜单按当前选择生成；数据为空时显示空状态。行高 30。
/// </summary>
internal sealed class Table : Grid
{
    public readonly ListBox List = new() { SelectionMode = SelectionMode.Extended };
    private readonly Grid header = new() { Height = 28 };
    private readonly Border empty = new() { Visibility = Visibility.Collapsed };
    private List<Column> columns = new();
    private List<JObj> rows = new();
    private int sortCol = -1;
    private bool sortDesc;

    public event Action<JObj>? Activated;
    public event Action<List<JObj>>? DeleteRequested;
    public event Action? SelectionChanged;
    public Func<List<JObj>, IEnumerable<MenuSpec?>>? MenuFor;
    /// <summary>行的工具提示</summary>
    public Func<JObj, string?>? TipFor;
    /// <summary>行的不透明度（停用的存储等）</summary>
    public Func<JObj, double>? OpacityFor;
    public double RowHeight = 30;

    public Table(IEnumerable<Column> cols)
    {
        RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        var headHost = K.Box(header, null, 0, TK.Border, new Thickness(4, 0, 4, 0), new Thickness(0, 0, 0, 1));
        Children.Add(headHost);
        Grid.SetRow(List, 1);
        Children.Add(List);
        Grid.SetRow(empty, 1);
        Children.Add(empty);
        List.SetValue(ScrollViewer.HorizontalScrollBarVisibilityProperty, ScrollBarVisibility.Disabled);
        List.MouseDoubleClick += (_, e) =>
        {
            if (ItemAt(e.OriginalSource as DependencyObject) is { } r) Activated?.Invoke(r);
        };
        List.PreviewKeyDown += (_, e) =>
        {
            if (e.Key == Key.Enter && Selected.Count == 1)
            {
                Activated?.Invoke(Selected[0]);
                e.Handled = true;
            }
            else if (e.Key == Key.Delete && Selected.Count > 0 && DeleteRequested != null)
            {
                DeleteRequested(Selected);
                e.Handled = true;
            }
        };
        List.SelectionChanged += (_, _) => SelectionChanged?.Invoke();
        List.ContextMenuOpening += (_, e) =>
        {
            if (MenuFor == null)
            {
                e.Handled = true;
                return;
            }
            // 在未选中的行上右键：先选中它
            if (ItemAt(Mouse.DirectlyOver as DependencyObject) is { } r && !Selected.Contains(r))
            {
                List.SelectedItems.Clear();
                Select(r);
            }
            var items = MenuFor(Selected).ToList();
            if (items.All(x => x == null))
            {
                e.Handled = true;
                return;
            }
            // 在打开前就地换掉菜单项（换掉 ContextMenu 对象本身不一定生效）
            var cm = List.ContextMenu ?? new ContextMenu();
            cm.Items.Clear();
            K.Fill(cm.Items, items);
            List.ContextMenu = cm;
        };
        List.ContextMenu = new ContextMenu();
        SetColumns(cols);
    }

    public void SetColumns(IEnumerable<Column> cols)
    {
        columns = cols.ToList();
        header.Children.Clear();
        header.ColumnDefinitions.Clear();
        for (var i = 0; i < columns.Count; i++)
        {
            var c = columns[i];
            header.ColumnDefinitions.Add(new ColumnDefinition { Width = c.Width > 0 ? new GridLength(c.Width) : new GridLength(1, GridUnitType.Star) });
            var idx = i;
            var label = K.Text(c.Header, 11.5, TK.Text2, FontWeights.SemiBold);
            var arrow = K.Icon(sortDesc ? "chevron-down" : "up", 9, TK.Text3);
            arrow.Visibility = idx == sortCol ? Visibility.Visible : Visibility.Collapsed;
            var b = new Btn { Padding = new Thickness(8, 0, 6, 0), HoverKey = c.SortKey != null ? TK.Hover : null, NormalKey = null, Child = K.Row(4, label, arrow) };
            if (c.Right) ((FrameworkElement)b.Child).HorizontalAlignment = HorizontalAlignment.Right;
            b.Cursor = c.SortKey != null ? Cursors.Hand : Cursors.Arrow;
            b.Click += () => SortBy(idx);
            Grid.SetColumn(b, i);
            header.Children.Add(b);
        }
        Render();
    }

    public void SortBy(int idx)
    {
        if (idx < 0 || idx >= columns.Count || columns[idx].SortKey == null) return;
        if (sortCol == idx) sortDesc = !sortDesc;
        else
        {
            sortCol = idx;
            sortDesc = false;
        }
        SetColumns(columns);
    }

    /// <summary>空状态（图标、标题、说明、可选按钮）</summary>
    public void SetEmpty(UIElement? content)
    {
        empty.Child = content;
    }

    public List<JObj> Rows => rows;

    public void SetRows(IEnumerable<JObj> data)
    {
        var keep = Selected.Select(KeyOf).ToHashSet();
        rows = data.ToList();
        Render();
        foreach (var it in List.Items.OfType<ListBoxItem>())
            if (it.Tag is JObj r && keep.Contains(KeyOf(r))) it.IsSelected = true;
    }

    private static string KeyOf(JObj r) => r.Str("path", r.Str("id", r.Str("name")));

    private void Render()
    {
        var data = rows;
        if (sortCol >= 0 && columns[sortCol].SortKey is { } key)
        {
            // 目录、存储始终排在文件前面
            var ordered = sortDesc ? rows.OrderBy(r => r.Bool("is_dir") ? 0 : 1).ThenByDescending(key, Comparer<IComparable>.Default) : rows.OrderBy(r => r.Bool("is_dir") ? 0 : 1).ThenBy(key, Comparer<IComparable>.Default);
            data = ordered.ToList();
        }
        List.Items.Clear();
        foreach (var r in data) List.Items.Add(RowItem(r));
        empty.Visibility = rows.Count == 0 && empty.Child != null ? Visibility.Visible : Visibility.Collapsed;
    }

    private ListBoxItem RowItem(JObj r)
    {
        var g = new Grid { Height = RowHeight, Background = Brushes.Transparent };
        for (var i = 0; i < columns.Count; i++)
        {
            var c = columns[i];
            g.ColumnDefinitions.Add(new ColumnDefinition { Width = c.Width > 0 ? new GridLength(c.Width) : new GridLength(1, GridUnitType.Star) });
            UIElement cell;
            try { cell = c.Cell(r); }
            catch (Exception e)
            {
                Log.Error("表格单元格出错：" + e.Message);
                cell = new TextBlock();
            }
            var host = new Border { Padding = new Thickness(8, 0, 8, 0), Child = cell, VerticalAlignment = VerticalAlignment.Center, ClipToBounds = true };
            Grid.SetColumn(host, i);
            g.Children.Add(host);
        }
        var item = new ListBoxItem { Content = g, Tag = r };
        if (OpacityFor != null) g.Opacity = OpacityFor(r);
        if (TipFor?.Invoke(r) is { Length: > 0 } tip) K.Tip(g, tip);
        AutomationProperties2.SetName(item, r.Str("name", r.Str("path", r.Str("id"))));
        return item;
    }

    private JObj? ItemAt(DependencyObject? d)
    {
        while (d != null && d is not ListBoxItem) d = d is Visual or System.Windows.Media.Media3D.Visual3D ? VisualTreeHelper.GetParent(d) : LogicalTreeHelper.GetParent(d);
        return (d as ListBoxItem)?.Tag as JObj;
    }

    public List<JObj> Selected => List.SelectedItems.OfType<ListBoxItem>().Select(i => i.Tag).OfType<JObj>().ToList();

    public void Select(JObj r)
    {
        foreach (var it in List.Items.OfType<ListBoxItem>())
            if (ReferenceEquals(it.Tag, r))
            {
                it.IsSelected = true;
                it.Focus();
            }
    }

    public void SelectAll() => List.SelectAll();
}

/// <summary>空状态：图标、标题、说明、可选按钮（docs/desktop.md §6.3：网络错误就地显示，不连续弹对话框）</summary>
internal static class EmptyState
{
    public static FrameworkElement Make(string icon, string title, string? detail = null, Btn? action = null)
    {
        var col = K.Col(8, K.Center(K.Icon(icon, 32, TK.Text3)), K.Center(K.Text(title, 14, TK.Text2, FontWeights.SemiBold)),
            detail == null ? null : K.Center(K.Text(detail, 12, TK.Text3, wrap: true)), action == null ? null : K.Center(action));
        col.MaxWidth = 420;
        col.HorizontalAlignment = HorizontalAlignment.Center;
        col.VerticalAlignment = VerticalAlignment.Center;
        foreach (var c in col.Children.OfType<TextBlock>()) c.TextAlignment = TextAlignment.Center;
        return col;
    }

    public static FrameworkElement Error(Exception e, Action retry) =>
        Make("error", L.T("common.load_failed"), Errors.Text(e), K.Button(L.T("common.retry"), retry, "refresh"));
}
