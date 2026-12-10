using System.IO;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>
/// 卡片（图标）视图（docs/design.md §3）：网格自适应列数，卡片最小宽度可调（96–240，Ctrl + 滚轮 / Ctrl + 加减号），拉伸占满一行；
/// 只为看得见的几行建卡片（几千个条目也不卡）。多选：单击、Ctrl / Shift、在空白处拖出框选；方向键移动、Enter 打开、Delete 删除；
/// 右键菜单与拖出由所属窗格提供。
/// </summary>
internal sealed class CardGrid : Grid
{
    public readonly ScrollViewer Scroll;
    private readonly CardPanel panel;
    private List<JObj> items = new();
    private readonly HashSet<string> selected = new(StringComparer.Ordinal);
    private int anchor = -1, focusIndex = -1;
    private double size = Browse.DefaultCard;

    /// <summary>建卡片的内容（缩略图区、文字），由窗格提供</summary>
    public Func<JObj, CardLayout, Card> MakeCard = (e, l) => new Card(e, l);
    public Func<List<JObj>, IEnumerable<MenuSpec?>>? MenuFor;
    public event Action<JObj>? Activated;
    public event Action? SelectionChanged;
    public event Action<List<JObj>>? DeleteRequested;
    public event Action<List<JObj>>? DragOut;
    /// <summary>请求改卡片大小（Ctrl + 滚轮 / 加减号），参数为变化量</summary>
    public event Action<double>? SizeRequested;

    public CardGrid()
    {
        panel = new CardPanel(this);
        Scroll = new ScrollViewer
        {
            Content = panel, VerticalScrollBarVisibility = ScrollBarVisibility.Auto, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled,
            CanContentScroll = false, Focusable = false, PanningMode = PanningMode.VerticalOnly,
        };
        Scroll.ScrollChanged += (_, e) =>
        {
            if (e.VerticalChange != 0 || e.ViewportHeightChange != 0 || e.ViewportWidthChange != 0) panel.InvalidateMeasure();
        };
        Children.Add(Scroll);
        Focusable = true;
        FocusVisualStyle = null;
        Background = Brushes.Transparent;
        PreviewMouseWheel += (_, e) =>
        {
            if ((Keyboard.Modifiers & ModifierKeys.Control) == 0) return;
            SizeRequested?.Invoke(e.Delta > 0 ? 12 : -12);
            e.Handled = true;
        };
        PreviewKeyDown += OnKey;
        panel.ContextMenu = new ContextMenu();
        panel.ContextMenuOpening += (_, e) =>
        {
            var items2 = MenuFor?.Invoke(Selected).ToList();
            if (items2 == null || items2.All(x => x == null))
            {
                e.Handled = true;
                return;
            }
            panel.ContextMenu.Items.Clear();
            K.Fill(panel.ContextMenu.Items, items2);
        };
        Theme.Changed.Watch(this, () => panel.Rebuild());
    }

    public List<JObj> Items => items;
    public double CardSize => size;

    public void SetItems(List<JObj> list, bool keepSelection = true)
    {
        items = list;
        if (keepSelection)
        {
            var keys = new HashSet<string>(list.Select(KeyOf), StringComparer.Ordinal);
            selected.RemoveWhere(k => !keys.Contains(k));
        }
        else selected.Clear();
        anchor = focusIndex = -1;
        panel.Rebuild();
        SelectionChanged?.Invoke();
    }

    public void SetSize(double s)
    {
        s = Browse.ClampCard(s);
        if (Math.Abs(s - size) < 0.5) return;
        size = s;
        panel.Rebuild();
    }

    public static string KeyOf(JObj e) => e.Str("path", e.Str("name"));

    public List<JObj> Selected => items.Where(e => selected.Contains(KeyOf(e))).ToList();

    public bool IsSelected(JObj e) => selected.Contains(KeyOf(e));

    public void SelectKeys(IEnumerable<string> keys)
    {
        selected.Clear();
        foreach (var k in keys) selected.Add(k);
        panel.UpdateSelection();
        SelectionChanged?.Invoke();
    }

    public void SelectAll() => SelectKeys(items.Select(KeyOf));

    private void SelectOnly(int i)
    {
        selected.Clear();
        if (i >= 0 && i < items.Count) selected.Add(KeyOf(items[i]));
        anchor = focusIndex = i;
        panel.UpdateSelection();
        SelectionChanged?.Invoke();
    }

    private void Toggle(int i)
    {
        var k = KeyOf(items[i]);
        if (!selected.Remove(k)) selected.Add(k);
        anchor = focusIndex = i;
        panel.UpdateSelection();
        SelectionChanged?.Invoke();
    }

    private void SelectRange(int to, bool add)
    {
        if (anchor < 0) anchor = to;
        if (!add) selected.Clear();
        for (var i = Math.Min(anchor, to); i <= Math.Max(anchor, to); i++) selected.Add(KeyOf(items[i]));
        focusIndex = to;
        panel.UpdateSelection();
        SelectionChanged?.Invoke();
    }

    // ---------- 鼠标 ----------

    private Point downAt;
    private int downIndex = -1;
    private bool deferSelect, dragging;
    private Point? bandFrom;
    private HashSet<string>? bandBase;

    internal void OnPanelDown(MouseButtonEventArgs e)
    {
        Focus();
        var p = e.GetPosition(panel);
        var i = panel.Layout.HitTest(p.X, p.Y, items.Count);
        var mods = Keyboard.Modifiers;
        if (e.ClickCount == 2 && i >= 0)
        {
            SelectOnly(i);
            Activated?.Invoke(items[i]);
            e.Handled = true;
            return;
        }
        downAt = p;
        downIndex = i;
        deferSelect = false;
        dragging = false;
        if (i >= 0)
        {
            if ((mods & ModifierKeys.Shift) != 0) SelectRange(i, (mods & ModifierKeys.Control) != 0);
            else if ((mods & ModifierKeys.Control) != 0) Toggle(i);
            else if (!IsSelected(items[i])) SelectOnly(i);
            else
            {
                // 已选中的条目：松开时（没拖动）再只选它，拖动时整组一起拖
                deferSelect = true;
                anchor = focusIndex = i;
            }
            panel.CaptureMouse();
        }
        else
        {
            // 空白处：开始框选（按住 Ctrl 时在原选择上追加）
            bandFrom = p;
            bandBase = (mods & ModifierKeys.Control) != 0 ? new HashSet<string>(selected, StringComparer.Ordinal) : new HashSet<string>(StringComparer.Ordinal);
            if ((mods & ModifierKeys.Control) == 0 && selected.Count > 0)
            {
                selected.Clear();
                panel.UpdateSelection();
                SelectionChanged?.Invoke();
            }
            panel.CaptureMouse();
        }
        e.Handled = true;
    }

    internal void OnPanelMove(MouseEventArgs e)
    {
        if (e.LeftButton != MouseButtonState.Pressed) return;
        var p = e.GetPosition(panel);
        if (bandFrom is { } from)
        {
            var r = new Rect(from, p);
            panel.ShowBand(r);
            var hit = new HashSet<string>(bandBase ?? new HashSet<string>(), StringComparer.Ordinal);
            foreach (var i in panel.IndexesIn(r, items.Count)) hit.Add(KeyOf(items[i]));
            if (!hit.SetEquals(selected))
            {
                selected.Clear();
                selected.UnionWith(hit);
                panel.UpdateSelection();
                SelectionChanged?.Invoke();
            }
            // 拖到边上时自动滚动
            var y = e.GetPosition(Scroll).Y;
            if (y < 8) Scroll.ScrollToVerticalOffset(Scroll.VerticalOffset - 18);
            else if (y > Scroll.ViewportHeight - 8) Scroll.ScrollToVerticalOffset(Scroll.VerticalOffset + 18);
            return;
        }
        if (downIndex < 0 || dragging) return;
        if (Math.Abs(p.X - downAt.X) < SystemParameters.MinimumHorizontalDragDistance && Math.Abs(p.Y - downAt.Y) < SystemParameters.MinimumVerticalDragDistance) return;
        dragging = true;
        deferSelect = false;
        panel.ReleaseMouseCapture();
        var sel = Selected;
        if (sel.Count > 0) DragOut?.Invoke(sel);
        downIndex = -1;
    }

    internal void OnPanelUp(MouseButtonEventArgs e)
    {
        panel.ReleaseMouseCapture();
        if (bandFrom != null)
        {
            bandFrom = null;
            bandBase = null;
            panel.HideBand();
        }
        else if (deferSelect && downIndex >= 0 && !dragging) SelectOnly(downIndex);
        deferSelect = false;
        downIndex = -1;
    }

    internal void OnPanelRightDown(MouseButtonEventArgs e)
    {
        Focus();
        var p = e.GetPosition(panel);
        var i = panel.Layout.HitTest(p.X, p.Y, items.Count);
        if (i < 0)
        {
            if (selected.Count > 0) SelectOnly(-1);
        }
        else if (!IsSelected(items[i])) SelectOnly(i);
    }

    // ---------- 键盘 ----------

    private void OnKey(object sender, KeyEventArgs e)
    {
        if (e.OriginalSource is TextBox) return;
        var ctrl = (Keyboard.Modifiers & ModifierKeys.Control) != 0;
        var shift = (Keyboard.Modifiers & ModifierKeys.Shift) != 0;
        var cols = Math.Max(1, panel.Layout.Columns);
        int Move(int d)
        {
            var from = focusIndex < 0 ? (d > 0 ? -1 : items.Count) : focusIndex;
            return Math.Max(0, Math.Min(items.Count - 1, from + d));
        }
        int target;
        switch (e.Key)
        {
            case Key.Left: target = Move(-1); break;
            case Key.Right: target = Move(1); break;
            case Key.Up: if ((Keyboard.Modifiers & ModifierKeys.Alt) != 0) return; target = Move(-cols); break;
            case Key.Down: target = Move(cols); break;
            case Key.Home: target = 0; break;
            case Key.End: target = items.Count - 1; break;
            case Key.Enter:
                if (Selected.Count == 1) Activated?.Invoke(Selected[0]);
                e.Handled = true;
                return;
            case Key.Delete:
                if (Selected.Count > 0) DeleteRequested?.Invoke(Selected);
                e.Handled = true;
                return;
            case Key.A when ctrl:
                SelectAll();
                e.Handled = true;
                return;
            case Key.OemPlus or Key.Add when ctrl:
                SizeRequested?.Invoke(16);
                e.Handled = true;
                return;
            case Key.OemMinus or Key.Subtract when ctrl:
                SizeRequested?.Invoke(-16);
                e.Handled = true;
                return;
            case Key.Apps:
                if (panel.ContextMenu != null)
                {
                    panel.ContextMenu.PlacementTarget = panel;
                    panel.ContextMenu.IsOpen = true;
                }
                e.Handled = true;
                return;
            default: return;
        }
        if (items.Count == 0) return;
        if (shift) SelectRange(target, ctrl);
        else SelectOnly(target);
        EnsureVisible(target);
        e.Handled = true;
    }

    public void EnsureVisible(int i)
    {
        var l = panel.Layout;
        if (i < 0 || l.Columns == 0) return;
        var top = l.Y(i);
        var bottom = top + l.CardHeight;
        if (top < Scroll.VerticalOffset) Scroll.ScrollToVerticalOffset(top - l.Pad);
        else if (bottom > Scroll.VerticalOffset + Scroll.ViewportHeight) Scroll.ScrollToVerticalOffset(bottom - Scroll.ViewportHeight + l.Pad);
    }

    /// <summary>某个卡片（拖放目标判断：放到文件夹卡片上）</summary>
    public JObj? ItemAt(Point inGrid)
    {
        var p = TranslatePoint(inGrid, panel);
        var i = panel.Layout.HitTest(p.X, p.Y, items.Count);
        return i >= 0 ? items[i] : null;
    }

    /// <summary>卡片的高亮（拖放时悬停在文件夹上）</summary>
    public void SetDropTarget(JObj? e) => panel.SetDropTarget(e == null ? null : KeyOf(e));
}

/// <summary>卡片网格的面板：只为可见的行（上下各多一行）建卡片，排布按 Browse.Layout</summary>
internal sealed class CardPanel : Panel
{
    private readonly CardGrid owner;
    private readonly Dictionary<int, Card> realized = new();
    private readonly Border band;
    public CardLayout Layout { get; private set; }
    private string? dropKey;

    public CardPanel(CardGrid owner)
    {
        this.owner = owner;
        Background = Brushes.Transparent;
        band = new Border { BorderThickness = new Thickness(1), CornerRadius = new CornerRadius(4), Visibility = Visibility.Collapsed, IsHitTestVisible = false };
        band.SetResourceReference(Border.BorderBrushProperty, TK.Accent);
        band.Background = Theme.BrushOf(Colors2.WithAlpha(Theme.Accent, 0.12));
        Panel.SetZIndex(band, 100);
        Children.Add(band);
        MouseLeftButtonDown += (_, e) => owner.OnPanelDown(e);
        MouseMove += (_, e) => owner.OnPanelMove(e);
        MouseLeftButtonUp += (_, e) => owner.OnPanelUp(e);
        MouseRightButtonDown += (_, e) => owner.OnPanelRightDown(e);
    }

    /// <summary>名字一行 + 次要信息一行 + 内边距</summary>
    private static double MetaHeight => Theme.Compact ? 46 : 54;

    public void Rebuild()
    {
        foreach (var c in realized.Values) Children.Remove(c);
        realized.Clear();
        band.Background = Theme.BrushOf(Colors2.WithAlpha(Theme.Accent, 0.12));
        InvalidateMeasure();
    }

    public void UpdateSelection()
    {
        foreach (var c in realized.Values) c.Selected = owner.IsSelected(c.Entry);
    }

    public void SetDropTarget(string? key)
    {
        if (dropKey == key) return;
        dropKey = key;
        foreach (var c in realized.Values) c.DropTarget = key != null && CardGrid.KeyOf(c.Entry) == key;
    }

    public void ShowBand(Rect r)
    {
        band.Visibility = Visibility.Visible;
        band.Tag = r;
        InvalidateArrange();
    }

    public void HideBand()
    {
        band.Visibility = Visibility.Collapsed;
        InvalidateArrange();
    }

    public IEnumerable<int> IndexesIn(Rect r, int count)
    {
        var l = Layout;
        if (l.Rows == 0) yield break;
        var (first, last) = l.RowsIn(r.Top, r.Bottom);
        for (var row = first; row <= last; row++)
            for (var col = 0; col < l.Columns; col++)
            {
                var i = row * l.Columns + col;
                if (i >= count) yield break;
                var cr = new Rect(l.X(i), l.Y(i), l.CardWidth, l.CardHeight);
                if (cr.IntersectsWith(r)) yield return i;
            }
    }

    protected override Size MeasureOverride(Size available)
    {
        var items = owner.Items;
        var width = double.IsInfinity(available.Width) ? owner.Scroll.ViewportWidth : available.Width;
        var old = Layout;
        Layout = Browse.Layout(width, owner.CardSize, items.Count, MetaHeight, Theme.Compact ? 10 : 12, Theme.Compact ? 12 : 14);
        if (old.Columns != Layout.Columns || Math.Abs(old.CardWidth - Layout.CardWidth) > 0.5 || Math.Abs(old.CardHeight - Layout.CardHeight) > 0.5)
        {
            foreach (var c in realized.Values) Children.Remove(c);
            realized.Clear();
        }
        var top = owner.Scroll.VerticalOffset;
        var vh = owner.Scroll.ViewportHeight > 0 ? owner.Scroll.ViewportHeight : 900;
        var (first, last) = Layout.RowsIn(top - Layout.CardHeight, top + vh + Layout.CardHeight);
        var want = new HashSet<int>();
        for (var row = first; row <= last; row++)
            for (var col = 0; col < Layout.Columns; col++)
            {
                var i = row * Layout.Columns + col;
                if (i < items.Count) want.Add(i);
            }
        foreach (var i in realized.Keys.Where(k => !want.Contains(k) || k >= items.Count).ToList())
        {
            Children.Remove(realized[i]);
            realized.Remove(i);
        }
        foreach (var i in want)
        {
            if (realized.TryGetValue(i, out var c) && ReferenceEquals(c.Entry, items[i])) continue;
            if (c != null) Children.Remove(c);
            Card card;
            try { card = owner.MakeCard(items[i], Layout); }
            catch (Exception e)
            {
                Log.Error("建卡片出错：" + e.Message);
                card = new Card(items[i], Layout);
            }
            card.Selected = owner.IsSelected(items[i]);
            card.DropTarget = dropKey != null && CardGrid.KeyOf(items[i]) == dropKey;
            realized[i] = card;
            Children.Add(card);
        }
        foreach (var c in realized.Values) c.Measure(new Size(Layout.CardWidth, Layout.CardHeight));
        band.Measure(available);
        return new Size(double.IsInfinity(width) ? 0 : width, Math.Max(Layout.TotalHeight, 0));
    }

    protected override Size ArrangeOverride(Size final)
    {
        foreach (var kv in realized) kv.Value.Arrange(new Rect(Layout.X(kv.Key), Layout.Y(kv.Key), Layout.CardWidth, Layout.CardHeight));
        if (band.Tag is Rect r && band.Visibility == Visibility.Visible) band.Arrange(r);
        else band.Arrange(new Rect(0, 0, 0, 0));
        return final;
    }
}

/// <summary>
/// 一张卡片：缩略图区（4:3）+ 名字（单行省略）+ 次要信息（大小 · 修改时间）；悬停时右上角出现快捷操作；选中时 2 像素强调色描边。
/// </summary>
internal class Card : Border
{
    public readonly JObj Entry;
    public readonly Grid Thumb = new();
    public readonly TextBlock NameText;
    public readonly TextBlock Sub;
    private readonly Border ring = new() { BorderThickness = new Thickness(1), CornerRadius = new CornerRadius(11), IsHitTestVisible = false, Visibility = Visibility.Collapsed };
    public readonly StackPanel Actions = new() { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right, VerticalAlignment = VerticalAlignment.Top, Margin = new Thickness(0, 8, 8, 0), Visibility = Visibility.Collapsed };
    private bool selected, hover, drop;
    public readonly double Scale;

    public Card(JObj e, CardLayout l)
    {
        Entry = e;
        Scale = Math.Max(0.7, Math.Min(1.6, l.CardWidth / 150));
        CornerRadius = new CornerRadius(12);
        BorderThickness = new Thickness(1);
        SnapsToDevicePixels = true;
        SetResourceReference(BackgroundProperty, TK.Surface);
        var g = new Grid();
        g.RowDefinitions.Add(new RowDefinition { Height = new GridLength(l.ThumbHeight) });
        g.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        Thumb.SetResourceReference(Panel.BackgroundProperty, TK.Surface2);
        Thumb.ClipToBounds = true;
        g.Children.Add(Thumb);
        NameText = K.Text("", 12.5, TK.Text, FontWeights.SemiBold);
        Sub = K.Text("", 11.5, TK.Text3);
        System.Windows.Documents.Typography.SetNumeralAlignment(Sub, FontNumeralAlignment.Tabular);
        var meta = new StackPanel { Margin = Theme.Compact ? new Thickness(9, 6, 9, 6) : new Thickness(10, 8, 10, 8), VerticalAlignment = VerticalAlignment.Center };
        meta.Children.Add(NameText);
        meta.Children.Add(Sub);
        Sub.Margin = new Thickness(0, 2, 0, 0);
        Grid.SetRow(meta, 1);
        g.Children.Add(meta);
        g.Children.Add(Actions);
        Grid.SetRowSpan(ring, 2);
        ring.Margin = new Thickness(0);
        ring.SetResourceReference(Border.BorderBrushProperty, TK.Accent);
        g.Children.Add(ring);
        // 圆角裁剪：缩略图（图片）不能盖住卡片的圆角
        g.Clip = new RectangleGeometry(new Rect(0, 0, l.CardWidth - 2, l.CardHeight - 2), 11, 11);
        Child = g;
        Cursor = Cursors.Arrow;
        UpdateLook();
        AutomationProperties2.SetName(this, e.Str("name"));
    }

    public bool Selected
    {
        get => selected;
        set { selected = value; UpdateLook(); }
    }

    public bool DropTarget
    {
        get => drop;
        set { drop = value; UpdateLook(); }
    }

    protected override void OnMouseEnter(MouseEventArgs e)
    {
        hover = true;
        UpdateLook();
        base.OnMouseEnter(e);
    }

    protected override void OnMouseLeave(MouseEventArgs e)
    {
        hover = false;
        UpdateLook();
        base.OnMouseLeave(e);
    }

    private void UpdateLook()
    {
        ring.Visibility = selected || drop ? Visibility.Visible : Visibility.Collapsed;
        BorderBrush = Theme.BrushOf(selected || drop ? Theme.Accent : hover ? Colors2.Mix(Theme.Line, Theme.Accent, 0.45) : Theme.Line);
        Actions.Visibility = hover && Actions.Children.Count > 0 ? Visibility.Visible : Visibility.Collapsed;
    }

    /// <summary>右上角的快捷操作按钮（悬停出现）</summary>
    public void AddAction(string icon, string tip, Action click)
    {
        var b = new Btn { Width = 26, Height = 26, CornerRadius = new CornerRadius(7), Child = K.Icon(icon, 13), NormalKey = null, Margin = new Thickness(4, 0, 0, 0) };
        b.Background = Theme.BrushOf(Colors2.WithAlpha(Theme.Surface, 0.94));
        b.HoverKey = TK.Surface2;
        b.SetResourceReference(TextElement2.ForegroundProperty, TK.Text2);
        b.Effect = new System.Windows.Media.Effects.DropShadowEffect { BlurRadius = 8, ShadowDepth = 1, Direction = 270, Opacity = Theme.Dark ? 0.4 : 0.12, Color = Colors.Black };
        b.Click += click;
        K.Tip(b, tip);
        Actions.Children.Add(b);
    }
}

/// <summary>TextElement.Foreground 的别名（Card 里给按钮设前景色）</summary>
internal static class TextElement2
{
    public static readonly DependencyProperty ForegroundProperty = System.Windows.Documents.TextElement.ForegroundProperty;
}

/// <summary>缩略图区里的图形：文件夹、文件类型标签、存储品牌方块、存储桶</summary>
internal static class CardArt
{
    /// <summary>强调色文件夹图形（docs/design.md §3）</summary>
    public static FrameworkElement Folder(double s)
    {
        var w = Math.Round(58 * s);
        var h = Math.Round(42 * s);
        var g = new Grid { Width = w, Height = h + 6 * s, HorizontalAlignment = HorizontalAlignment.Center, VerticalAlignment = VerticalAlignment.Center, IsHitTestVisible = false };
        var tab = new Border { Width = Math.Round(24 * s), Height = Math.Round(10 * s), CornerRadius = new CornerRadius(5 * s, 5 * s, 0, 0), HorizontalAlignment = HorizontalAlignment.Left, VerticalAlignment = VerticalAlignment.Top };
        tab.SetResourceReference(Border.BackgroundProperty, TK.Accent);
        tab.Opacity = 0.75;
        var body = new Border { Height = h, CornerRadius = new CornerRadius(7 * s), VerticalAlignment = VerticalAlignment.Bottom };
        body.SetResourceReference(Border.BackgroundProperty, TK.Accent);
        body.Opacity = 0.92;
        g.Children.Add(tab);
        g.Children.Add(body);
        return g;
    }

    /// <summary>按类型着色的文件标签：底部写扩展名；视频、音频、图片在中间加一个图标</summary>
    public static FrameworkElement FileTag(string name, double s)
    {
        var kind = Browse.FileKind(name, false);
        var color = Colors2.Parse(Browse.KindColor(kind, Theme.Dark));
        var tag = new Border
        {
            Width = Math.Round(44 * s), Height = Math.Round(52 * s), CornerRadius = new CornerRadius(8 * s), Background = Theme.BrushOf(color),
            HorizontalAlignment = HorizontalAlignment.Center, VerticalAlignment = VerticalAlignment.Center, IsHitTestVisible = false,
        };
        var g = new Grid();
        // 右上角折角
        var fold = new Border { Width = 12 * s, Height = 12 * s, HorizontalAlignment = HorizontalAlignment.Right, VerticalAlignment = VerticalAlignment.Top, CornerRadius = new CornerRadius(0, 8 * s, 0, 4 * s), Background = Theme.BrushOf(Colors2.WithAlpha(Colors.White, 0.32)) };
        g.Children.Add(fold);
        var icon = kind switch { "video" => "play", "audio" => "audio", "image" => "image", "code" => "code", "archive" => "archive", _ => null };
        if (icon != null)
        {
            var i = new IconView(icon, Math.Round(14 * s)) { Foreground = Brushes.White, HorizontalAlignment = HorizontalAlignment.Center, VerticalAlignment = VerticalAlignment.Center, Margin = new Thickness(0, 0, 0, 10 * s), Opacity = 0.95 };
            g.Children.Add(i);
        }
        var label = Browse.TagText(name);
        if (label.Length > 0)
        {
            var t = new TextBlock
            {
                Text = label, Foreground = Brushes.White, FontWeight = FontWeights.Bold, FontSize = Math.Max(8, Math.Round(10 * s)),
                HorizontalAlignment = HorizontalAlignment.Center, VerticalAlignment = VerticalAlignment.Bottom, Margin = new Thickness(0, 0, 0, 6 * s),
            };
            g.Children.Add(t);
        }
        tag.Child = g;
        return tag;
    }

    /// <summary>存储的品牌色方块（根目录与侧栏共用）</summary>
    public static Border BrandSquare(string driver, string name, double px, double fontSize)
    {
        var (abbr, color) = Browse.Brand(driver, name, L.IsZh);
        var t = new TextBlock { Text = abbr, Foreground = Brushes.White, FontWeight = FontWeights.Bold, FontSize = abbr.Length > 2 ? fontSize * 0.78 : fontSize, HorizontalAlignment = HorizontalAlignment.Center, VerticalAlignment = VerticalAlignment.Center };
        return new Border { Width = px, Height = px, CornerRadius = new CornerRadius(px * 0.28), Background = Theme.BrushOf(Colors2.Parse(color)), Child = t, VerticalAlignment = VerticalAlignment.Center, SnapsToDevicePixels = true };
    }

    /// <summary>存储桶：强调色浅底方块里一个桶图标</summary>
    public static FrameworkElement Bucket(double s)
    {
        var b = new Border { Width = Math.Round(50 * s), Height = Math.Round(50 * s), CornerRadius = new CornerRadius(12 * s), HorizontalAlignment = HorizontalAlignment.Center, VerticalAlignment = VerticalAlignment.Center, IsHitTestVisible = false };
        b.SetResourceReference(Border.BackgroundProperty, TK.AccentSoft);
        var i = K.Icon("bucket", Math.Round(24 * s), TK.AccentInk);
        i.HorizontalAlignment = HorizontalAlignment.Center;
        b.Child = i;
        return b;
    }
}

/// <summary>
/// 图片与视频缩略图：可见的卡片才取。先取 GET /fs/thumb?size=small（网盘生成的缩略图 / 视频封面，或内核缩小的原图，docs/spec.md §15.6）；
/// 没有时图片再走原来的办法（≤ 12 MB 的 png / jpg / gif / bmp / tif / ico / webp / heic，经 /fs/content 读取后解码成 320 像素宽），视频显示类型标签。
/// 最多 3 个同时读，最近 300 张留在内存里；取不到的记住不再试。
/// </summary>
internal static class ThumbCache
{
    private static readonly Dictionary<string, BitmapSource?> Cache = new(StringComparer.Ordinal);
    private static readonly LinkedList<string> Order = new();
    private static readonly Dictionary<string, List<Action<BitmapSource>>> Waiting = new(StringComparer.Ordinal);
    private static readonly SemaphoreSlim Gate = new(3);
    private static readonly HashSet<string> Exts = new(StringComparer.Ordinal) { "png", "jpg", "jpeg", "gif", "bmp", "tif", "tiff", "ico", "webp", "heic" };
    /// <summary>正在读取的张数（自测等它归零再取图）</summary>
    public static int Pending;

    public static bool Supported(JObj e) => !e.Bool("is_dir") && e.Str("kind").Length == 0 && e.Long("size", -1) > 0
        && (Browse.FileKind(e.Str("name"), false) is "image" or "video" || Exts.Contains(Browse.Ext(e.Str("name"))));

    /// <summary>/fs/thumb 没有时能不能读原图自己缩小（原来的办法）</summary>
    private static bool ReadOriginal(JObj e) => Exts.Contains(Browse.Ext(e.Str("name"))) && e.Long("size", -1) is > 0 and <= 12L * 1024 * 1024;

    /// <summary>解码成最宽 width 像素的位图（已冻结，可跨线程用）</summary>
    public static BitmapSource Decode(byte[] bytes, int width = 0)
    {
        var img = new BitmapImage();
        img.BeginInit();
        img.CacheOption = BitmapCacheOption.OnLoad;
        if (width > 0) img.DecodePixelWidth = width;
        img.CreateOptions = BitmapCreateOptions.IgnoreColorProfile;
        img.StreamSource = new MemoryStream(bytes);
        img.EndInit();
        img.Freeze();
        return img;
    }

    private static string KeyOf(Api api, JObj e) => api.Prefix + "|" + e.Str("path") + "|" + e.Long("size") + "|" + e.Str("mod_time");

    /// <summary>取缩略图：已有时立即回调，否则读完后在界面线程回调（失败不回调）</summary>
    public static void Get(Api api, JObj e, Action<BitmapSource> done)
    {
        var key = KeyOf(api, e);
        if (Cache.TryGetValue(key, out var hit))
        {
            if (hit != null) done(hit);
            return;
        }
        if (Waiting.TryGetValue(key, out var list))
        {
            list.Add(done);
            return;
        }
        Waiting[key] = new List<Action<BitmapSource>> { done };
        Pending++;
        var path = e.Str("path");
        var size = (int)e.Long("size");
        var original = ReadOriginal(e);
        Task.Run(async () =>
        {
            BitmapSource? bmp = null;
            await Gate.WaitAsync().ConfigureAwait(false);
            try
            {
                try { bmp = Decode(await api.Thumb(path, "small").ConfigureAwait(false)); }
                catch (Exception ex)
                {
                    if (Errors.Code(ex) is not ("not_supported" or "not_found")) Log.Info($"缩略图 {path} 取 /fs/thumb 失败：{ex.Message}");
                }
                if (bmp == null && original)
                {
                    try { bmp = Decode(await api.ReadPrefix(path, size + 1).ConfigureAwait(false), 320); }
                    catch (Exception ex) { Log.Info($"缩略图 {path} 不可用：{ex.Message}"); }
                }
            }
            finally { Gate.Release(); }
            Ui.Post(() =>
            {
                Pending--;
                Cache[key] = bmp;
                Order.AddLast(key);
                while (Order.Count > 300)
                {
                    Cache.Remove(Order.First!.Value);
                    Order.RemoveFirst();
                }
                if (Waiting.TryGetValue(key, out var cbs))
                {
                    Waiting.Remove(key);
                    if (bmp != null)
                        foreach (var cb in cbs) cb(bmp);
                }
            });
        });
    }
}
