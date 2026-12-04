using System.Windows;
using System.Windows.Controls;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>
/// 主窗口右侧的一页：标题、工具栏、可选的搜索、内容。Load 取数据并渲染；出错时在内容区就地显示错误与「重试」
/// （docs/desktop.md §6.3，不连续弹对话框）。
/// </summary>
internal abstract class Page : Border
{
    public abstract string Id { get; }
    public abstract string Title { get; }
    /// <summary>工具栏右侧的按钮（页面切换、语言切换时重建）</summary>
    public virtual IEnumerable<UIElement?> Toolbar() => Array.Empty<UIElement?>();
    public virtual bool Searchable => false;
    public virtual string SearchPlaceholder => L.T("common.search_ph");
    public virtual void Search(string q) { }

    protected Api Api => AppState.Api;
    protected readonly Border Content = new();
    private readonly Spinner spinner = K.Spin(16);
    private int loading;
    private bool built;

    protected Page()
    {
        var g = new Grid();
        g.Children.Add(Content);
        spinner.HorizontalAlignment = HorizontalAlignment.Right;
        spinner.VerticalAlignment = VerticalAlignment.Top;
        spinner.Margin = new Thickness(0, 10, 14, 0);
        spinner.Visibility = Visibility.Collapsed;
        g.Children.Add(spinner);
        Child = g;
    }

    /// <summary>第一次显示时构建界面（控件、表格）</summary>
    protected abstract void Build();

    /// <summary>取数据并填进界面</summary>
    protected abstract Task Load();

    public void EnsureBuilt()
    {
        if (built) return;
        built = true;
        Build();
    }

    public void Reload() => Ui.Run(ReloadAsync);

    public async Task ReloadAsync()
    {
        EnsureBuilt();
        loading++;
        spinner.Visibility = Visibility.Visible;
        try { await Load(); }
        catch (Exception e)
        {
            Log.Error($"页面 {Id} 加载失败：{e.Message}");
            OnLoadError(e);
        }
        finally
        {
            if (--loading == 0) spinner.Visibility = Visibility.Collapsed;
        }
    }

    /// <summary>加载失败：默认把内容换成错误与「重试」</summary>
    protected virtual void OnLoadError(Exception e) => Content.Child = EmptyState.Error(e, Reload);

    /// <summary>执行一个操作，失败时弹出错误，之后刷新本页</summary>
    protected void Run(Func<Task> f, bool reload = true) => Ui.Run(async () =>
    {
        try { await f(); }
        catch (OperationCanceledException) { return; }
        catch (Exception e)
        {
            Dialogs.Error(L.T("common.failed"), Errors.Text(e));
        }
        if (reload) await ReloadAsync();
    });

    /// <summary>页面顶部的说明行（左边文字、右边「i」气泡）</summary>
    protected static FrameworkElement Hint(string text, string? info = null) =>
        K.Margin(K.Row(6, K.Muted(text, 12), info == null ? null : K.Info(info)), 16, 10, 16, 6);
}
