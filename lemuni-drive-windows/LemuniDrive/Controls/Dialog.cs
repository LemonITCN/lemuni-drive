using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Shell;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>
/// 对话框：独立的模态窗口（属主为主窗口、不进任务栏），自绘标题栏与主题一致；标题、内容区、底部按钮区。
/// 内容在构造时就建好（Root），自测可以不显示窗口直接把 Root 离屏渲染。
/// </summary>
internal class Dialog : Window
{
    public static Window? DefaultOwner;
    /// <summary>自测时为 true：任何对话框都不显示（Confirm 返回 false）</summary>
    public static bool Suppress;

    public readonly Grid Root = new();
    public readonly Border Body = new();
    public readonly Flex Footer = new() { Horizontal = true, Spacing = 8 };
    public readonly TextBlock ErrorText;
    private readonly TextBlock titleText;
    private readonly Border footerHost;

    public Dialog(string title, double width, double? height = null, bool resizable = false)
    {
        Title = title;
        Width = width;
        if (height is { } h) Height = h;
        else SizeToContent = SizeToContent.Height;
        MinWidth = Math.Min(width, 320);
        MinHeight = 140;
        ShowInTaskbar = false;
        ResizeMode = resizable ? ResizeMode.CanResize : ResizeMode.NoResize;
        WindowStartupLocation = WindowStartupLocation.CenterOwner;
        UseLayoutRounding = true;
        SetResourceReference(BackgroundProperty, TK.Bg);
        SetResourceReference(ForegroundProperty, TK.Text);
        SetResourceReference(FontFamilyProperty, TK.UiFont);
        FontSize = 12;
        TextOptions.SetTextFormattingMode(this, TextFormattingMode.Display);
        // 属于当前激活的窗口（设置窗口里弹出的对话框盖在设置窗口上），否则属于主窗口
        Window? active = null;
        try { active = Application.Current?.Windows.OfType<Window>().FirstOrDefault(w => w.IsActive && w.IsVisible && w != this); }
        catch { }
        if (active != null) Owner = active;
        else if (DefaultOwner is { IsLoaded: true } o && o != this) Owner = o;
        if (AppIcon.Image is { } icon) Icon = icon;
        WindowChrome.SetWindowChrome(this, new WindowChrome
        {
            CaptionHeight = 38,
            ResizeBorderThickness = resizable ? new Thickness(6) : new Thickness(0),
            GlassFrameThickness = new Thickness(0, 0, 0, 1),
            CornerRadius = new CornerRadius(0),
            UseAeroCaptionButtons = false,
        });

        titleText = K.Text(title, 12.5, TK.Text, FontWeights.SemiBold);
        var close = K.IconButton("close", L.T("common.close"), () => Cancel(), 14, 30);
        var bar = K.Row(8, K.Grow(titleText), close);
        bar.Height = 38;
        bar.Margin = new Thickness(16, 0, 6, 0);

        Body.Padding = new Thickness(18, 4, 18, 16);
        ErrorText = K.Error("");
        ErrorText.Visibility = Visibility.Collapsed;
        // 底部错误与按钮同一行：按钮一般不超过 200 宽，错误文字占其余部分（太窄会挤成很多行）
        ErrorText.MaxWidth = Math.Max(200, width - 200);
        footerHost = K.Box(K.Row(8, K.Grow(new Border { Child = ErrorText }), Footer), TK.BgAlt, 0, TK.Border, new Thickness(18, 10, 18, 10), new Thickness(0, 1, 0, 0));

        Root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        Root.RowDefinitions.Add(new RowDefinition { Height = height == null ? GridLength.Auto : new GridLength(1, GridUnitType.Star) });
        Root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        Root.Children.Add(bar);
        Grid.SetRow(Body, 1);
        Root.Children.Add(Body);
        Grid.SetRow(footerHost, 2);
        Root.Children.Add(footerHost);
        Root.SetResourceReference(Grid.BackgroundProperty, TK.Bg);
        Root.LayoutTransform = new ScaleTransform(Theme.Zoom, Theme.Zoom);
        Content = new Border { Child = Root, BorderThickness = new Thickness(1), SnapsToDevicePixels = true };
        ((Border)Content).SetResourceReference(Border.BorderBrushProperty, TK.BorderStrong);
        PreviewKeyDown += (_, e) =>
        {
            if (e.Key == Key.Escape && !e.Handled)
            {
                e.Handled = true;
                Cancel();
            }
        };
        SourceInitialized += (_, _) => Theme.ApplyWindowFrame(this);
    }

    public string Heading
    {
        get => titleText.Text;
        set { titleText.Text = value; Title = value; }
    }

    public void SetBody(UIElement content, bool scroll = false)
    {
        Region.Detach(content);
        Body.Child = scroll ? K.Scroll(content) : content;
    }

    public void HideFooter() => footerHost.Visibility = Visibility.Collapsed;

    public Btn AddButton(string text, Action click, BtnKind kind = BtnKind.Secondary, string? icon = null)
    {
        var b = K.Button(text, click, icon, kind);
        Footer.Children.Add(b);
        return b;
    }

    public void ClearError() => ShowError((string?)null);

    public void ShowError(string? message)
    {
        ErrorText.Text = message ?? "";
        ErrorText.Visibility = string.IsNullOrEmpty(message) ? Visibility.Collapsed : Visibility.Visible;
    }

    public void ShowError(Exception e) => ShowError(Errors.Text(e));

    /// <summary>关闭并返回 false（Esc、右上角关闭）</summary>
    public virtual void Cancel()
    {
        if (!CanCancel()) return;
        try { DialogResult = false; }
        catch (InvalidOperationException) { Close(); }
    }

    /// <summary>运行中的操作可以拒绝关闭</summary>
    protected virtual bool CanCancel() => true;

    public void Accept()
    {
        try { DialogResult = true; }
        catch (InvalidOperationException) { Close(); }
    }

    /// <summary>自测：对话框不显示，改交给这里离屏渲染</summary>
    public static Action<Dialog>? Suppressed;

    public bool ShowModal()
    {
        if (Suppress)
        {
            Suppressed?.Invoke(this);
            return false;
        }
        try { return ShowDialog() == true; }
        catch (Exception e)
        {
            Log.Error("对话框出错：" + e);
            return false;
        }
    }
}

/// <summary>应用图标：程序目录里的 Resources\LemuniDrive.ico；没有时运行时绘制同一个图形（与 Web 的 favicon.svg 相同）</summary>
internal static class AppIcon
{
    private static ImageSource? image;

    public static ImageSource? Image
    {
        get
        {
            if (image != null) return image;
            try
            {
                var ico = IOPath.Combine(AppInfo.BaseDir, "Resources", "LemuniDrive.ico");
                if (System.IO.File.Exists(ico))
                {
                    image = System.Windows.Media.Imaging.BitmapFrame.Create(new Uri(ico, UriKind.Absolute));
                    return image;
                }
                image = Render(64);
            }
            catch { }
            return image;
        }
    }

    /// <summary>品牌标（图形见 Theme/BrandMark.g.cs，由 scripts/brand/gen-brand.py 生成）</summary>
    public static System.Windows.Media.Imaging.BitmapSource Render(int px, bool badge = false)
    {
        var dv = new DrawingVisual();
        using (var dc = dv.RenderOpen())
        {
            var s = px / LemuniDrive.Theme.BrandMark.Size;
            dc.PushTransform(new ScaleTransform(s, s));
            var bg = new LinearGradientBrush(Colors2.Parse(LemuniDrive.Theme.BrandMark.BgTop), Colors2.Parse(LemuniDrive.Theme.BrandMark.BgBottom), 90);
            var r = LemuniDrive.Theme.BrandMark.Radius;
            dc.DrawRoundedRectangle(bg, null, new Rect(0, 0, 1024, 1024), r, r);
            var fg = new LinearGradientBrush
            {
                MappingMode = BrushMappingMode.Absolute,
                StartPoint = new Point(LemuniDrive.Theme.BrandMark.GradX1, LemuniDrive.Theme.BrandMark.GradY1),
                EndPoint = new Point(LemuniDrive.Theme.BrandMark.GradX2, LemuniDrive.Theme.BrandMark.GradY2),
            };
            foreach (var (o, c) in LemuniDrive.Theme.BrandMark.Stops) fg.GradientStops.Add(new GradientStop(Colors2.Parse(c), o));
            dc.DrawGeometry(fg, null, Geometry.Parse(LemuniDrive.Theme.BrandMark.Glyph));
            if (badge) dc.DrawEllipse(new SolidColorBrush(Colors2.Parse("#e5484d")), new Pen(Brushes.White, 48), new Point(832, 192), 160, 160);
            dc.Pop();
        }
        var bmp = new System.Windows.Media.Imaging.RenderTargetBitmap(px, px, 96, 96, PixelFormats.Pbgra32);
        bmp.Render(dv);
        bmp.Freeze();
        return bmp;
    }

    /// <summary>托盘图标（System.Drawing.Icon）；badge 为真时右上角带红点（需要处理）</summary>
    public static System.Drawing.Icon TrayIcon(bool badge = false)
    {
        try
        {
            var ico = IOPath.Combine(AppInfo.BaseDir, "Resources", "LemuniDrive.ico");
            if (!badge && System.IO.File.Exists(ico)) return new System.Drawing.Icon(ico, 16, 16);
            var src = Render(32, badge);
            var enc = new System.Windows.Media.Imaging.PngBitmapEncoder();
            enc.Frames.Add(System.Windows.Media.Imaging.BitmapFrame.Create(src));
            using var ms = new System.IO.MemoryStream();
            enc.Save(ms);
            ms.Position = 0;
            using var bmp = new System.Drawing.Bitmap(ms);
            var h = bmp.GetHicon();
            var icon = (System.Drawing.Icon)System.Drawing.Icon.FromHandle(h).Clone();
            DestroyIcon(h);
            return icon;
        }
        catch { return System.Drawing.SystemIcons.Application; }
    }

    [DllImport("user32.dll")]
    private static extern bool DestroyIcon(IntPtr handle);
}

/// <summary>错误文本：接口错误的 message 已是给人看的话（spec §15）</summary>
internal static class Errors
{
    public static string Text(Exception e)
    {
        if (e is AggregateException ae && ae.InnerException != null) e = ae.InnerException;
        if (e is TimeoutException) return L.IsZh ? "后台服务响应超时" : "The background service did not respond in time";
        return e.Message;
    }

    public static string Code(Exception e) => (e as ApiError)?.Code ?? (e.InnerException as ApiError)?.Code ?? "";
}

/// <summary>常用对话框</summary>
internal static class Dialogs
{
    public static bool Confirm(string title, string message, string? ok = null, bool danger = false, string? cancel = null)
    {
        if (Dialog.Suppress) return false;
        var d = new Dialog(title, 440);
        var result = false;
        d.SetBody(K.Text(message, 12.5, TK.Text2, wrap: true));
        d.AddButton(cancel ?? L.T("common.cancel"), d.Cancel);
        d.AddButton(ok ?? L.T("common.ok"), () => { result = true; d.Accept(); }, danger ? BtnKind.Danger : BtnKind.Primary);
        d.ShowModal();
        return result;
    }

    /// <summary>两个选项加取消：返回 0 / 1，取消为 -1（重名时「保留两者 / 替换」）</summary>
    public static int Choose(string title, string message, string first, string second)
    {
        if (Dialog.Suppress) return -1;
        var d = new Dialog(title, 460);
        var result = -1;
        d.SetBody(K.Text(message, 12.5, TK.Text2, wrap: true));
        d.AddButton(L.T("common.cancel"), d.Cancel);
        d.AddButton(second, () => { result = 1; d.Accept(); });
        d.AddButton(first, () => { result = 0; d.Accept(); }, BtnKind.Primary);
        d.ShowModal();
        return result;
    }

    public static string? Prompt(string title, string label, string initial = "", string? ok = null, string placeholder = "")
    {
        if (Dialog.Suppress) return null;
        var d = new Dialog(title, 420);
        var field = new Field(initial, placeholder);
        string? result = null;
        void Ok()
        {
            if (field.Text.Trim().Length == 0) return;
            result = field.Text.Trim();
            d.Accept();
        }
        field.Submitted += Ok;
        d.SetBody(K.Col(8, label.Length > 0 ? K.Text(label, 12, TK.Text2) : null, field));
        d.AddButton(L.T("common.cancel"), d.Cancel);
        d.AddButton(ok ?? L.T("common.ok"), Ok, BtnKind.Primary);
        d.Loaded += (_, _) => field.FocusInput();
        d.ShowModal();
        return result;
    }

    public static void Error(string title, string message)
    {
        if (Dialog.Suppress) return;
        var d = new Dialog(title, 520);
        var text = K.Selectable(message, 12, TK.Text2, mono: message.Contains('\n'));
        text.MaxHeight = 360;
        d.SetBody(text);
        d.AddButton(L.T("common.copy"), () => Clipboard2.SetText(message));
        d.AddButton(L.T("common.ok"), d.Accept, BtnKind.Primary);
        d.ShowModal();
    }

}

/// <summary>剪贴板（失败时重试几次：别的程序可能正占着剪贴板）</summary>
internal static class Clipboard2
{
    public static bool SetText(string text)
    {
        for (var i = 0; i < 5; i++)
        {
            try
            {
                Clipboard.SetDataObject(new DataObject(DataFormats.UnicodeText, text), true);
                return true;
            }
            catch (COMException) { Thread.Sleep(30); }
            catch (Exception e)
            {
                Log.Error("写剪贴板失败：" + e.Message);
                return false;
            }
        }
        return false;
    }

    public static string? GetText()
    {
        for (var i = 0; i < 5; i++)
        {
            try { return Clipboard.ContainsText() ? Clipboard.GetText() : null; }
            catch (COMException) { Thread.Sleep(30); }
            catch { return null; }
        }
        return null;
    }
}

/// <summary>窗口底部居中的轻提示（复制成功、开始传输、网络错误等就地显示，不弹一连串对话框）</summary>
internal static class Toast
{
    public static Panel? Host;

    public static void Success(string text) => Show(text, "success");
    public static void Info(string text) => Show(text, "info");
    public static void Error(string text) => Show(text, "error");
    public static void Error(Exception e) => Show(Errors.Text(e), "error");

    public static void Show(string text, string kind)
    {
        if (kind == "error") Log.Error("提示：" + text);
        if (Host == null)
        {
            if (kind != "error") Log.Info("提示：" + text);
            return;
        }
        // 深色胶囊（docs/design.md 的剪贴板提示）：底色取主文字色、文字取窗口底色，深浅色下都反相
        var color = kind == "error" ? TK.Danger : TK.Win;
        var icon = kind switch { "error" => "error", "success" => "success", _ => "info" };
        Border? card = null;
        var close = K.IconButton("close", L.T("common.close"), () => Remove(card!), 11, 22, fg: TK.Win);
        close.HoverKey = null;
        var msg = K.Text(text, 12.5, TK.Win, wrap: true);
        msg.MaxWidth = 440;
        card = K.Box(K.Row(8, K.Top(K.Margin(K.Icon(icon, 14, color), 0, 1, 0, 0)), K.Grow(msg), K.Top(close)), TK.Text, 18, null, new Thickness(16, 7, 6, 7));
        card.Margin = new Thickness(0, 6, 0, 0);
        card.Effect = new System.Windows.Media.Effects.DropShadowEffect { BlurRadius = 18, ShadowDepth = 4, Direction = 270, Opacity = 0.22, Color = Colors.Black };
        card.HorizontalAlignment = HorizontalAlignment.Center;
        Host.Children.Add(card);
        while (Host.Children.Count > 4) Host.Children.RemoveAt(0);
        Ui.After(kind == "error" ? 9000 : 4000, () => Remove(card));
    }

    private static void Remove(Border card)
    {
        if (Host != null && Host.Children.Contains(card)) Host.Children.Remove(card);
    }
}
