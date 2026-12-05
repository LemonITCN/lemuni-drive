using System.Windows;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using System.Windows.Input;
using System.Windows.Media;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>列表视图的一列：编号（持久化列宽与显示用）、表头、默认宽度、是否可选列、默认是否显示、单元格、排序键</summary>
internal sealed class ColumnSpec
{
    public string Id = "";
    public string Header = "";
    public double Width = 120;
    public bool Optional;
    public bool DefaultOn = true;
    public bool Right;
    /// <summary>排序键（Browse.Sort 的 key）；null 为不能按这一列排序</summary>
    public string? Sort;
    public Func<JObj, UIElement> Cell = _ => new TextBlock();

    public static ColumnSpec Text(string id, string header, Func<JObj, string> text, double width, string? sort, bool right = false, bool optional = false, bool on = true, bool mono = false) => new()
    {
        Id = id, Header = header, Width = width, Sort = sort, Right = right, Optional = optional, DefaultOn = on,
        Cell = r =>
        {
            var t = K.Text(text(r), 12, TK.Text2, mono: mono);
            System.Windows.Documents.Typography.SetNumeralAlignment(t, FontNumeralAlignment.Tabular);
            if (right) t.HorizontalAlignment = HorizontalAlignment.Right;
            return t;
        },
    };
}

/// <summary>
/// 列表（详细信息）视图（docs/design.md §3）：像资源管理器「详细信息」/ 访达列表——点表头排序、拖动表头边线调列宽、右键表头选择显示哪些列；
/// 行高随密度；斑马纹；多选（Ctrl / Shift）、全键盘操作、Enter 打开、Delete 删除；行虚拟化（几千行也流畅）。
/// 列宽与显示哪些列全局记在界面偏好里（Prefs.ListColumns）。
/// </summary>
internal sealed class DetailsList : Grid
{
    public readonly ListBox List = new() { SelectionMode = SelectionMode.Extended, AlternationCount = 2 };
    private readonly Grid header = new();
    private readonly Border headerHost;
    private readonly TranslateTransform headerShift = new();
    private List<ColumnSpec> all = new();
    private List<ColumnSpec> visible = new();
    private readonly Dictionary<string, double> widths = new(StringComparer.Ordinal);
    private readonly HashSet<DetailsRow> rows = new();
    private string sortKey = "name";
    private bool sortDesc;
    private List<JObj> items = new();

    public event Action<JObj>? Activated;
    public event Action? SelectionChanged;
    public event Action<List<JObj>>? DeleteRequested;
    public event Action<List<JObj>>? DragOut;
    /// <summary>点了表头：请求按 key 排序（同一列再点为反向），由窗格改 ViewState 后再 SetItems</summary>
    public event Action<string>? SortRequested;
    public Func<List<JObj>, IEnumerable<MenuSpec?>>? MenuFor;
    public Func<JObj, double>? OpacityFor;
    public Func<JObj, string?>? TipFor;

    public DetailsList()
    {
        RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        header.Height = 30;
        header.RenderTransform = headerShift;
        headerHost = new Border { Child = header, ClipToBounds = true, Padding = new Thickness(8, 0, 8, 0), BorderThickness = new Thickness(0, 0, 0, 1) };
        headerHost.SetResourceReference(Border.BorderBrushProperty, TK.Line);
        headerHost.ContextMenu = new ContextMenu();
        headerHost.ContextMenuOpening += (_, e) =>
        {
            headerHost.ContextMenu.Items.Clear();
            K.Fill(headerHost.ContextMenu.Items, ColumnMenu());
        };
        Children.Add(headerHost);
        Grid.SetRow(List, 1);
        Children.Add(List);
        List.Padding = new Thickness(0, 4, 0, 8);
        List.SetValue(ScrollViewer.HorizontalScrollBarVisibilityProperty, ScrollBarVisibility.Auto);
        List.SetValue(VirtualizingPanel.ScrollUnitProperty, ScrollUnit.Pixel);
        List.ItemContainerStyle = Application.Current?.TryFindResource("lm.DetailsItem") as Style;
        var tpl = new DataTemplate { VisualTree = new FrameworkElementFactory(typeof(DetailsRow)) };
        tpl.Seal();
        List.ItemTemplate = tpl;
        List.Loaded += (_, _) =>
        {
            if (FindScroll(List) is { } sv) sv.ScrollChanged += (_, _) => headerShift.X = -sv.HorizontalOffset;
        };
        List.MouseDoubleClick += (_, e) =>
        {
            if (RowAt(e.OriginalSource as DependencyObject) is { } r) Activated?.Invoke(r);
        };
        List.PreviewKeyDown += OnKey;
        List.SelectionChanged += (_, _) => SelectionChanged?.Invoke();
        List.PreviewMouseLeftButtonDown += OnDown;
        List.PreviewMouseMove += OnMove;
        List.PreviewMouseLeftButtonUp += OnUp;
        List.ContextMenu = new ContextMenu();
        List.ContextMenuOpening += (_, e) =>
        {
            if (MenuFor == null)
            {
                e.Handled = true;
                return;
            }
            var hit = RowAt(Mouse.DirectlyOver as DependencyObject);
            if (hit == null && Mouse.DirectlyOver != null && e.CursorLeft >= 0) List.SelectedItems.Clear();
            else if (hit != null && !Selected.Contains(hit))
            {
                List.SelectedItems.Clear();
                SelectKeys(new[] { CardGrid.KeyOf(hit) });
            }
            var specs = MenuFor(Selected).ToList();
            if (specs.All(x => x == null))
            {
                e.Handled = true;
                return;
            }
            List.ContextMenu.Items.Clear();
            K.Fill(List.ContextMenu.Items, specs);
        };
        LoadPrefs();
        Theme.Changed.Watch(this, RefreshRows);
    }

    // ---------- 列 ----------

    private void LoadPrefs()
    {
        var p = Prefs.ListColumns;
        foreach (var kv in p.ObjOrEmpty("widths")) widths[kv.Key] = Json.AsNumber(kv.Value, 0);
    }

    private bool Shown(ColumnSpec c)
    {
        if (!c.Optional) return true;
        var shown = Prefs.ListColumns.ObjOrEmpty("shown");
        return shown.Has(c.Id) ? shown.Bool(c.Id) : c.DefaultOn;
    }

    public double WidthOf(ColumnSpec c) => widths.TryGetValue(c.Id, out var w) && w >= 40 ? w : c.Width;

    public IReadOnlyList<ColumnSpec> VisibleColumns => visible;

    /// <summary>换一套列（普通目录 / 存储桶列表 / 根目录 / 搜索结果）</summary>
    public void SetColumns(List<ColumnSpec> cols)
    {
        all = cols;
        visible = cols.Where(Shown).ToList();
        BuildHeader();
        RefreshRows();
    }

    public void SetSort(string key, bool desc)
    {
        sortKey = key;
        sortDesc = desc;
        BuildHeader();
    }

    private IEnumerable<MenuSpec?> ColumnMenu()
    {
        yield return MenuSpec.Head(L.T("win.files.columns"));
        foreach (var c in all)
        {
            var col = c;
            var on = visible.Contains(c);
            yield return new MenuSpec(c.Header, col.Optional ? () => ToggleColumn(col, !on) : null, Checked: on, Enabled: col.Optional);
        }
        yield return MenuSpec.Sep;
        yield return new MenuSpec(L.T("win.files.columns_reset"), ResetColumns, "refresh");
    }

    private void ToggleColumn(ColumnSpec c, bool on)
    {
        var p = Prefs.ListColumns;
        var shown = p.Obj("shown") ?? new JObj();
        shown[c.Id] = on;
        p["shown"] = shown;
        Prefs.ListColumns = p;
        SetColumns(all);
    }

    private void ResetColumns()
    {
        widths.Clear();
        Prefs.ListColumns = new JObj();
        SetColumns(all);
    }

    private void SaveWidths()
    {
        var p = Prefs.ListColumns;
        var w = new JObj();
        foreach (var kv in widths) w[kv.Key] = Math.Round(kv.Value);
        p["widths"] = w;
        Prefs.ListColumns = p;
    }

    private void BuildHeader()
    {
        header.Children.Clear();
        header.ColumnDefinitions.Clear();
        for (var i = 0; i < visible.Count; i++)
        {
            var c = visible[i];
            header.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(WidthOf(c)) });
            var label = K.Text(c.Header, 11.5, TK.Text2, FontWeights.SemiBold);
            var on = c.Sort != null && c.Sort == sortKey;
            var arrow = K.Icon(sortDesc ? "chevron-down" : "chevron-up", 9, TK.Text2);
            arrow.Visibility = on ? Visibility.Visible : Visibility.Collapsed;
            var content = K.Row(4, label, arrow);
            content.HorizontalAlignment = c.Right ? HorizontalAlignment.Right : HorizontalAlignment.Left;
            var b = new Btn { Padding = new Thickness(8, 0, 10, 0), HoverKey = c.Sort != null ? TK.Hover : null, NormalKey = null, Child = content, CornerRadius = new CornerRadius(6), Margin = new Thickness(0, 3, 0, 3) };
            b.Cursor = c.Sort != null ? Cursors.Hand : Cursors.Arrow;
            var key = c.Sort;
            if (key != null) b.Click += () => SortRequested?.Invoke(key);
            AutomationProperties2.SetName(b, c.Header);
            Grid.SetColumn(b, i);
            header.Children.Add(b);
            var grip = new Thumb { Width = 9, HorizontalAlignment = HorizontalAlignment.Right, Margin = new Thickness(0, 0, -5, 0), Style = Application.Current?.TryFindResource("lm.ColumnGrip") as Style };
            var col = c;
            var idx = i;
            grip.DragDelta += (_, e) =>
            {
                var w = Math.Max(48, WidthOf(col) + e.HorizontalChange);
                widths[col.Id] = w;
                header.ColumnDefinitions[idx].Width = new GridLength(w);
                foreach (var r in rows) r.UpdateWidths();
            };
            grip.DragCompleted += (_, _) => SaveWidths();
            Grid.SetColumn(grip, i);
            Panel.SetZIndex(grip, 2);
            header.Children.Add(grip);
        }
        header.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
    }

    public double TotalWidth => visible.Sum(WidthOf);

    internal void Register(DetailsRow r, bool on)
    {
        if (on) rows.Add(r);
        else rows.Remove(r);
    }

    private void RefreshRows()
    {
        foreach (var r in rows.ToList()) r.Rebuild();
    }

    // ---------- 数据与选择 ----------

    public List<JObj> Items => items;

    public void SetItems(List<JObj> list)
    {
        var keep = new HashSet<string>(Selected.Select(CardGrid.KeyOf), StringComparer.Ordinal);
        items = list;
        List.ItemsSource = list.Select((x, i) => new RowVm(x, this)).ToList();
        if (keep.Count > 0) SelectKeys(keep);
    }

    public List<JObj> Selected => List.SelectedItems.OfType<RowVm>().Select(r => r.Item).ToList();

    public void SelectKeys(IEnumerable<string> keys)
    {
        var set = new HashSet<string>(keys, StringComparer.Ordinal);
        List.SelectedItems.Clear();
        if (List.ItemsSource is not IEnumerable<RowVm> vms) return;
        foreach (var vm in vms)
            if (set.Contains(CardGrid.KeyOf(vm.Item))) List.SelectedItems.Add(vm);
    }

    public void SelectAll() => List.SelectAll();

    public void ScrollToTop() => FindScroll(List)?.ScrollToTop();

    private static JObj? RowAt(DependencyObject? d)
    {
        while (d != null && d is not ListBoxItem) d = d is Visual or System.Windows.Media.Media3D.Visual3D ? VisualTreeHelper.GetParent(d) : LogicalTreeHelper.GetParent(d);
        return ((d as ListBoxItem)?.DataContext as RowVm)?.Item;
    }

    private static ScrollViewer? FindScroll(DependencyObject d)
    {
        if (d is ScrollViewer sv) return sv;
        for (var i = 0; i < VisualTreeHelper.GetChildrenCount(d); i++)
            if (FindScroll(VisualTreeHelper.GetChild(d, i)) is { } f) return f;
        return null;
    }

    private void OnKey(object sender, KeyEventArgs e)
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
    }

    // ---------- 拖出（按住已选中的行拖动时整组拖出，不改变选择） ----------

    private Point downAt;
    private JObj? downRow;
    private bool deferSelect;

    private void OnDown(object sender, MouseButtonEventArgs e)
    {
        downRow = RowAt(e.OriginalSource as DependencyObject);
        downAt = e.GetPosition(List);
        deferSelect = false;
        if (downRow != null && e.ClickCount == 1 && Keyboard.Modifiers == ModifierKeys.None && Selected.Count > 1 && Selected.Contains(downRow))
        {
            deferSelect = true;
            List.Focus();
            e.Handled = true;
        }
    }

    private void OnMove(object sender, MouseEventArgs e)
    {
        if (e.LeftButton != MouseButtonState.Pressed || downRow == null) return;
        var p = e.GetPosition(List);
        if (Math.Abs(p.X - downAt.X) < SystemParameters.MinimumHorizontalDragDistance && Math.Abs(p.Y - downAt.Y) < SystemParameters.MinimumVerticalDragDistance) return;
        var sel = Selected;
        if (!sel.Contains(downRow)) return;
        downRow = null;
        deferSelect = false;
        DragOut?.Invoke(sel);
    }

    private void OnUp(object sender, MouseButtonEventArgs e)
    {
        if (deferSelect && downRow != null) SelectKeys(new[] { CardGrid.KeyOf(downRow) });
        deferSelect = false;
        downRow = null;
    }

    public JObj? ItemAt(Point inList) => RowAt(List.InputHitTest(TranslatePoint(inList, List)) as DependencyObject);
}

/// <summary>列表一行的数据（带上所属列表，行控件按它的列来画）</summary>
internal sealed class RowVm
{
    public readonly JObj Item;
    public readonly DetailsList Owner;
    public RowVm(JObj item, DetailsList owner) { Item = item; Owner = owner; }
}

/// <summary>列表的一行：按所属列表当前的列与列宽画单元格（虚拟化回收时随 DataContext 重画）</summary>
internal sealed class DetailsRow : Grid
{
    private RowVm? vm;

    public DetailsRow()
    {
        Background = Brushes.Transparent;
        DataContextChanged += (_, _) => Rebuild();
        Loaded += (_, _) => vm?.Owner.Register(this, true);
        Unloaded += (_, _) => vm?.Owner.Register(this, false);
    }

    public void Rebuild()
    {
        var old = vm;
        vm = DataContext as RowVm;
        if (old != null && !ReferenceEquals(old.Owner, vm?.Owner)) old.Owner.Register(this, false);
        if (vm != null && IsLoaded) vm.Owner.Register(this, true);
        Children.Clear();
        ColumnDefinitions.Clear();
        if (vm == null) return;
        Height = Theme.RowHeight;
        var cols = vm.Owner.VisibleColumns;
        for (var i = 0; i < cols.Count; i++)
        {
            var c = cols[i];
            ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(vm.Owner.WidthOf(c)) });
            UIElement cell;
            try { cell = c.Cell(vm.Item); }
            catch (Exception e)
            {
                Log.Error("列表单元格出错：" + e.Message);
                cell = new TextBlock();
            }
            var host = new Border { Padding = new Thickness(8, 0, 10, 0), Child = cell, VerticalAlignment = VerticalAlignment.Center, ClipToBounds = true };
            Grid.SetColumn(host, i);
            Children.Add(host);
        }
        ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        MinWidth = vm.Owner.TotalWidth;
        Opacity = vm.Owner.OpacityFor?.Invoke(vm.Item) ?? 1;
        ToolTip = null;
        if (vm.Owner.TipFor?.Invoke(vm.Item) is { Length: > 0 } tip) K.Tip(this, tip);
        AutomationProperties2.SetName(this, vm.Item.Str("name"));
    }

    public void UpdateWidths()
    {
        if (vm == null) return;
        var cols = vm.Owner.VisibleColumns;
        for (var i = 0; i < cols.Count && i < ColumnDefinitions.Count; i++) ColumnDefinitions[i].Width = new GridLength(vm.Owner.WidthOf(cols[i]));
        MinWidth = vm.Owner.TotalWidth;
    }
}

/// <summary>卡片大小滑块（96–240，像资源管理器调图标大小）：拖动、点轨道、方向键</summary>
internal sealed class SizeSlider : FrameworkElement
{
    private double value;
    public double Min = Browse.MinCard, Max = Browse.MaxCard;
    public event Action<double>? Changed;

    public SizeSlider(double v)
    {
        value = v;
        Width = 92;
        Height = 22;
        Focusable = true;
        Cursor = Cursors.Hand;
        FocusVisualStyle = null;
        Theme.Changed.Watch(this, InvalidateVisual);
        AutomationProperties2.SetName(this, L.T("win.files.card_size"));
    }

    public double Value
    {
        get => value;
        set
        {
            var v = Math.Max(Min, Math.Min(Max, Math.Round(value)));
            if (Math.Abs(v - this.value) < 0.5) return;
            this.value = v;
            InvalidateVisual();
        }
    }

    private void SetFromUser(double v)
    {
        var old = value;
        Value = v;
        if (Math.Abs(old - value) >= 0.5) Changed?.Invoke(value);
    }

    private double Pos(double v) => 7 + (ActualWidth - 14) * (v - Min) / (Max - Min);

    protected override void OnRender(DrawingContext dc)
    {
        dc.DrawRectangle(Brushes.Transparent, null, new Rect(0, 0, ActualWidth, ActualHeight));
        var y = ActualHeight / 2;
        var x = Pos(value);
        dc.DrawRoundedRectangle(Theme.BrushOf(Theme.Line), null, new Rect(7, y - 2, ActualWidth - 14, 4), 2, 2);
        dc.DrawRoundedRectangle(Theme.BrushOf(Theme.Accent), null, new Rect(7, y - 2, Math.Max(0, x - 7), 4), 2, 2);
        dc.DrawEllipse(Theme.BrushOf(Theme.Surface), Theme.PenOf(IsKeyboardFocused ? Theme.Accent : Theme.BorderStrong, 1.2), new Point(x, y), 6.5, 6.5);
    }

    protected override void OnMouseLeftButtonDown(MouseButtonEventArgs e)
    {
        Focus();
        CaptureMouse();
        Drag(e.GetPosition(this).X);
        e.Handled = true;
    }

    protected override void OnMouseMove(MouseEventArgs e)
    {
        if (IsMouseCaptured) Drag(e.GetPosition(this).X);
    }

    protected override void OnMouseLeftButtonUp(MouseButtonEventArgs e)
    {
        ReleaseMouseCapture();
        e.Handled = true;
    }

    private void Drag(double x) => SetFromUser(Min + (Max - Min) * Math.Max(0, Math.Min(1, (x - 7) / Math.Max(1, ActualWidth - 14))));

    protected override void OnKeyDown(KeyEventArgs e)
    {
        if (e.Key is Key.Left or Key.Down) SetFromUser(value - 8);
        else if (e.Key is Key.Right or Key.Up) SetFromUser(value + 8);
        else return;
        e.Handled = true;
    }

    protected override void OnGotKeyboardFocus(KeyboardFocusChangedEventArgs e) { InvalidateVisual(); base.OnGotKeyboardFocus(e); }
    protected override void OnLostKeyboardFocus(KeyboardFocusChangedEventArgs e) { InvalidateVisual(); base.OnLostKeyboardFocus(e); }
}

/// <summary>
/// 加载骨架（docs/design.md §6）：卡片视图为一排排骨架卡片，列表视图为骨架行；带一道缓慢移动的高光。
/// </summary>
internal sealed class Skeleton : FrameworkElement
{
    private readonly bool cards;
    private readonly double size;
    private readonly TranslateTransform shine = new();

    public Skeleton(bool cards, double size)
    {
        this.cards = cards;
        this.size = size;
        IsHitTestVisible = false;
        Loaded += (_, _) => shine.BeginAnimation(TranslateTransform.XProperty, new System.Windows.Media.Animation.DoubleAnimation(-1, 1, TimeSpan.FromMilliseconds(1300)) { RepeatBehavior = System.Windows.Media.Animation.RepeatBehavior.Forever });
        Unloaded += (_, _) => shine.BeginAnimation(TranslateTransform.XProperty, null);
        Theme.Changed.Watch(this, InvalidateVisual);
    }

    protected override void OnRender(DrawingContext dc)
    {
        var a = Theme.Surface2;
        var b = Theme.Line;
        var brush = new LinearGradientBrush(new GradientStopCollection { new(a, 0), new(b, 0.5), new(a, 1) }, new Point(0, 0), new Point(1, 0))
        {
            RelativeTransform = shine, SpreadMethod = GradientSpreadMethod.Repeat,
        };
        var w = ActualWidth;
        var h = ActualHeight;
        if (cards)
        {
            var l = Browse.Layout(w, size, 64, Theme.Compact ? 46 : 54, Theme.Compact ? 10 : 12, Theme.Compact ? 12 : 14);
            for (var i = 0; i < 64; i++)
            {
                var y = l.Y(i);
                if (y > h) break;
                dc.DrawRoundedRectangle(brush, null, new Rect(l.X(i), y, l.CardWidth, l.CardHeight), 12, 12);
            }
            return;
        }
        var rh = Theme.RowHeight;
        var widths = new[] { 0.42, 0.3, 0.36, 0.25, 0.38, 0.33 };
        for (var i = 0; ; i++)
        {
            var y = 8 + i * rh;
            if (y > h) break;
            var cy = y + rh / 2;
            dc.DrawRoundedRectangle(brush, null, new Rect(18, cy - 8, 16, 16), 4, 4);
            dc.DrawRoundedRectangle(brush, null, new Rect(44, cy - 5, Math.Max(40, (w - 60) * widths[i % widths.Length]), 10), 5, 5);
            if (w > 520) dc.DrawRoundedRectangle(brush, null, new Rect(w - 300, cy - 5, 120, 10), 5, 5);
            if (w > 420) dc.DrawRoundedRectangle(brush, null, new Rect(w - 140, cy - 5, 70, 10), 5, 5);
        }
    }
}
