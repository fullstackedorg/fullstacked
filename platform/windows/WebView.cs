using Microsoft.UI.Dispatching;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;
using Microsoft.Web.WebView2.Core;
using System;
using System.Collections.Generic;
using System.IO;
using System.Linq;
using System.Text;
using System.Threading;
using System.Threading.Tasks;
using Windows.Storage.Streams;

namespace FullStacked
{
    internal partial class WebView : Window
    {
        private byte ctx;
        public byte GetCtx() => this.ctx;

        // Delivers an auth result (query of fullstacked-auth://auth?...) to the page, like the
        // auth window of the other platforms
        public void postAuthResult(string query)
        {
            string escaped = query.Replace("\\", "\\\\").Replace("`", "\\`");
            _ = this.coreWebView2?.ExecuteScriptAsync(
                "window.postMessage(Object.fromEntries(new URLSearchParams(`" + escaped + "`)), \"*\")");
        }
        private CoreWebView2Controller controller;
        // held for the lifetime of the window: CsWinRT drops the event handlers of a
        // collected projection, so once the GC runs WebResourceRequested stops firing
        // (requests fall through to the network) or crashes with an AccessViolation
        private CoreWebView2 coreWebView2;
        private CoreWebView2Environment environment;
        private bool isClosed = false;

        private static readonly object envLock = new();
        private static Task<CoreWebView2Environment> sharedEnvironmentTask;
        private static Task<CoreWebView2Environment> GetEnvironmentAsync()
        {
            lock (envLock)
            {
                if (sharedEnvironmentTask == null || sharedEnvironmentTask.IsFaulted)
                {
                    sharedEnvironmentTask = CoreWebView2Environment.CreateAsync().AsTask();
                }
                return sharedEnvironmentTask;
            }
        }

        // calls, stream frames and requests of the page (Bridge.cs)
        public readonly Bridge bridge;

        public WebView(byte ctx, PinData pin = null)
        {
            this.ctx = ctx;
            this.bridge = new Bridge(ctx, this.DispatcherQueue);

            this.Title = pin?.Name ?? "FullStacked";
            this.AppWindow.SetIcon(pin != null && File.Exists(pin.Ico) ? pin.Ico : "Assets/Window-Icon.ico");
            if (pin != null)
            {
                Pins.SetWindowIdentity(WinRT.Interop.WindowNative.GetWindowHandle(this), pin);
            }

            this.AppWindow.Changed += delegate (Microsoft.UI.Windowing.AppWindow sender, Microsoft.UI.Windowing.AppWindowChangedEventArgs args)
            {
                if (args.DidPositionChange)
                {
                    this.controller?.NotifyParentWindowPositionChanged();
                    // a move fires no resize in the page: tell it, so it saves the
                    // window's frame (parentWindow) and a reload keeps the position
                    _ = this.coreWebView2?.ExecuteScriptAsync(
                        "dispatchEvent(new Event(\"fullstacked-window-move\"))");
                }
                if (args.DidSizeChange)
                {
                    this.UpdateBounds();
                }
            };

            this.SizeChanged += delegate (object sender, WindowSizeChangedEventArgs args)
            {
                this.UpdateBounds();
            };

            this.Activated += delegate (object sender, WindowActivatedEventArgs args)
            {
                if (args.WindowActivationState != WindowActivationState.Deactivated)
                {
                    App.singleton.lastActiveCtx = this.ctx;
                    // links claimed alike go to the window focused last
                    App.core.focused(this.ctx);
                    this.controller?.MoveFocus(CoreWebView2MoveFocusReason.Programmatic);
                }
            };

            this.Closed += delegate (object sender, WindowEventArgs args)
            {
                this.isClosed = true;
                this.bridge.Close();
                this.controller?.Close();
                this.controller = null;
                this.coreWebView2 = null;
            };

            // behind the page until it paints: the system's background
            this.Content = new Grid { Background = new Microsoft.UI.Xaml.Media.SolidColorBrush(SystemBackground()) };

            this.InitWebView();

            this.Activate();
        }

        // Until a page paints, its window and webview show the system's background
        // (light or dark, as Windows is set), never a white page: the core holds the
        // page's scripts until its first frame (core/internal/router/first-paint.go)
        private static Windows.UI.Color SystemBackground() =>
            new Windows.UI.ViewManagement.UISettings().GetColorValue(Windows.UI.ViewManagement.UIColorType.Background);

        [System.Runtime.InteropServices.DllImport("user32.dll")]
        private static extern bool SetForegroundWindow(IntPtr hWnd);

        // GET /focus: restored if minimized, in front of the other windows
        public void BringToFront()
        {
            if (this.AppWindow.Presenter is Microsoft.UI.Windowing.OverlappedPresenter presenter &&
                presenter.State == Microsoft.UI.Windowing.OverlappedPresenterState.Minimized)
            {
                presenter.Restore();
            }
            this.Activate();
            SetForegroundWindow(WinRT.Interop.WindowNative.GetWindowHandle(this));
        }

        private const uint SWP_NOSIZE = 0x0001;
        private const uint SWP_NOMOVE = 0x0002;
        private const uint SWP_NOACTIVATE = 0x0010;
        private const uint SWP_SHOWWINDOW = 0x0040;

        [System.Runtime.InteropServices.DllImport("user32.dll")]
        private static extern bool SetWindowPos(IntPtr hWnd, IntPtr hWndInsertAfter, int X, int Y, int cx, int cy, uint uFlags);

        [System.Runtime.InteropServices.DllImport("user32.dll")]
        private static extern bool EnumChildWindows(IntPtr hWndParent, EnumChildProc lpEnumFunc, IntPtr lParam);

        private delegate bool EnumChildProc(IntPtr hWnd, IntPtr lParam);

        [System.Runtime.InteropServices.DllImport("user32.dll", SetLastError = true, CharSet = System.Runtime.InteropServices.CharSet.Auto)]
        private static extern int GetClassName(IntPtr hWnd, StringBuilder lpClassName, int nMaxCount);

        [System.Runtime.InteropServices.DllImport("user32.dll")]
        private static extern int GetWindowLong(IntPtr hWnd, int nIndex);

        [System.Runtime.InteropServices.DllImport("user32.dll")]
        [return: System.Runtime.InteropServices.MarshalAs(System.Runtime.InteropServices.UnmanagedType.Bool)]
        private static extern bool GetWindowRect(IntPtr hWnd, out RECT lpRect);

        [System.Runtime.InteropServices.StructLayout(System.Runtime.InteropServices.LayoutKind.Sequential)]
        private struct RECT { public int Left, Top, Right, Bottom; }

        [System.Runtime.InteropServices.DllImport("user32.dll")]
        private static extern short GetKeyState(int nVirtKey);

        [System.Runtime.InteropServices.DllImport("user32.dll")]
        private static extern short GetAsyncKeyState(int nVirtKey);

        [System.Runtime.InteropServices.DllImport("user32.dll")]
        private static extern bool EnableWindow(IntPtr hWnd, bool bEnable);

        [System.Runtime.InteropServices.DllImport("user32.dll")]
        private static extern int SetWindowLong(IntPtr hWnd, int nIndex, int dwNewLong);

        private void EnsureChildOnTop()
        {
            try
            {
                IntPtr hwnd = WinRT.Interop.WindowNative.GetWindowHandle(this);
                EnumChildWindows(hwnd, (childHwnd, lParam) =>
                {
                    var sb = new StringBuilder(256);
                    GetClassName(childHwnd, sb, 256);
                    string className = sb.ToString();
                    if (className.Contains("DesktopChildSiteBridge") || className.Contains("InputSiteWindowClass"))
                    {
                        EnableWindow(childHwnd, false);
                        int exStyle = GetWindowLong(childHwnd, -20);
                        SetWindowLong(childHwnd, -20, exStyle | 0x00000020 /* WS_EX_TRANSPARENT */);
                        SetWindowPos(childHwnd, (IntPtr)1 /* HWND_BOTTOM */, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_NOACTIVATE);
                    }
                    else if (className.StartsWith("Chrome_WidgetWin_0"))
                    {
                        SetWindowPos(childHwnd, IntPtr.Zero /* HWND_TOP */, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_NOACTIVATE | SWP_SHOWWINDOW);
                    }
                    return true;
                }, IntPtr.Zero);
            }
            catch { }
        }

        private void UpdateBounds()
        {
            if (this.controller == null) return;

            var clientSize = this.AppWindow.ClientSize;
            if (clientSize.Width > 0 && clientSize.Height > 0)
            {
                this.controller.IsVisible = true;
                this.controller.Bounds = new Windows.Foundation.Rect(0, 0, clientSize.Width, clientSize.Height);
                this.EnsureChildOnTop();
            }
            else
            {
                this.controller.IsVisible = false;
            }
        }

        // A page's fullscreen element (a <video>'s fullscreen button, requestFullscreen())
        // takes the whole screen, as in a browser: WebView2 only fills its own bounds.
        // Leaving it gives back the window as it was, unless it was already in kiosk.
        private void FollowFullScreenElement(CoreWebView2 coreWebView2)
        {
            Microsoft.UI.Windowing.AppWindowPresenter presenterBefore = null;
            coreWebView2.ContainsFullScreenElementChanged += (sender, _) =>
            {
                if (this.isClosed) return;
                if (sender.ContainsFullScreenElement)
                {
                    if (this.AppWindow.Presenter.Kind == Microsoft.UI.Windowing.AppWindowPresenterKind.FullScreen) return;
                    presenterBefore = this.AppWindow.Presenter;
                    this.AppWindow.SetPresenter(Microsoft.UI.Windowing.AppWindowPresenterKind.FullScreen);
                }
                else if (presenterBefore != null)
                {
                    this.AppWindow.SetPresenter(presenterBefore);
                    presenterBefore = null;
                }
            };
        }

        async public void InitWebView()
        {
            try
            {
                this.environment = await GetEnvironmentAsync();
                if (this.isClosed) return;

                IntPtr hwnd = WinRT.Interop.WindowNative.GetWindowHandle(this);
                var windowRef = CoreWebView2ControllerWindowReference.CreateFromWindowHandle((ulong)(nint)hwnd);

                this.controller = await this.environment.CreateCoreWebView2ControllerAsync(windowRef);
                if (this.isClosed)
                {
                    this.controller?.Close();
                    this.controller = null;
                    return;
                }

                this.controller.BoundsMode = CoreWebView2BoundsMode.UseRawPixels;
                this.controller.DefaultBackgroundColor = SystemBackground();
                this.UpdateBounds();
                this.controller.IsVisible = true;
                this.EnsureChildOnTop();
                this.controller.MoveFocus(CoreWebView2MoveFocusReason.Programmatic);

                this.controller.AcceleratorKeyPressed += delegate (CoreWebView2Controller sender, CoreWebView2AcceleratorKeyPressedEventArgs e)
                {
                    if (e.KeyEventKind == CoreWebView2KeyEventKind.KeyDown || e.KeyEventKind == CoreWebView2KeyEventKind.SystemKeyDown)
                    {
                        bool isCtrl = (GetKeyState(0x11) & 0x8000) != 0 || (GetAsyncKeyState(0x11) & 0x8000) != 0;
                        bool isShift = (GetKeyState(0x10) & 0x8000) != 0 || (GetAsyncKeyState(0x10) & 0x8000) != 0;
                        if (isCtrl && isShift && e.VirtualKey == (uint)Windows.System.VirtualKey.T)
                        {
                            e.Handled = true;
                            this.DispatcherQueue.TryEnqueue(() => App.Singleton.Safe());
                        }
                        // Ctrl+Shift+C goes to the page (copy in the shell) instead of
                        // inspect element, the devtools stay on F12 and Ctrl+Shift+I
                        else if (isCtrl && isShift && e.VirtualKey == (uint)Windows.System.VirtualKey.C)
                        {
                            e.IsBrowserAcceleratorKeyEnabled = false;
                        }
                    }
                };

                var coreWebView2 = this.coreWebView2 = this.controller.CoreWebView2;

            this.bridge.Attach(coreWebView2, this.environment);
            this.StartTitleBarSync(coreWebView2);
            this.FollowFullScreenElement(coreWebView2);
            coreWebView2.AddWebResourceRequestedFilter("*", CoreWebView2WebResourceContext.All);
            coreWebView2.WebResourceRequested += async delegate (CoreWebView2 sender, CoreWebView2WebResourceRequestedEventArgs args)
            {
                Uri uri = new(args.Request.Uri);

                if (uri.Host != "localhost")
                {
                    return;
                }

                String pathname = uri.LocalPath;

                IRandomAccessStream stream;
                string headers;

                if (pathname.StartsWith("/resize")) {
                    var queryParams = this.parseQueryParams(uri);

                    using (args.GetDeferral())
                    {
                        TaskCompletionSource<byte[]> resizeTcs = new(TaskCreationOptions.RunContinuationsAsynchronously);
                        byte[] responseBuffer = [];

                        this.DispatcherQueue.TryEnqueue(() =>
                        {
                            try
                            {
                                if (queryParams.TryGetValue("size", out string sizeVal) && !string.IsNullOrEmpty(sizeVal))
                                {
                                    if (sizeVal == "kiosk")
                                    {
                                        this.AppWindow.SetPresenter(Microsoft.UI.Windowing.AppWindowPresenterKind.FullScreen);
                                    }
                                    else if (sizeVal == "fullscreen")
                                    {
                                        this.AppWindow.SetPresenter(Microsoft.UI.Windowing.AppWindowPresenterKind.Default);
                                        var overlappedPresenter = this.AppWindow.Presenter as Microsoft.UI.Windowing.OverlappedPresenter;
                                        if (overlappedPresenter != null)
                                        {
                                            overlappedPresenter.Maximize();
                                        }
                                    }
                                    else
                                    {
                                        string[] parts = sizeVal.Split(':');
                                        if (parts.Length >= 2)
                                        {
                                            int w = int.Parse(parts[0]);
                                            int h = int.Parse(parts[1]);

                                            if (this.AppWindow.Presenter.Kind == Microsoft.UI.Windowing.AppWindowPresenterKind.FullScreen)
                                            {
                                                this.AppWindow.SetPresenter(Microsoft.UI.Windowing.AppWindowPresenterKind.Default);
                                            }
                                            var overlappedPresenter = this.AppWindow.Presenter as Microsoft.UI.Windowing.OverlappedPresenter;
                                            if (overlappedPresenter != null && overlappedPresenter.State == Microsoft.UI.Windowing.OverlappedPresenterState.Maximized)
                                            {
                                                overlappedPresenter.Restore();
                                            }

                                            if (parts.Length == 4)
                                            {
                                                int x = int.Parse(parts[2]);
                                                int y = int.Parse(parts[3]);
                                                this.AppWindow.MoveAndResize(new Windows.Graphics.RectInt32(x, y, w, h));
                                            }
                                            else
                                            {
                                                int currentW = this.AppWindow.Size.Width;
                                                int currentH = this.AppWindow.Size.Height;
                                                int currentX = this.AppWindow.Position.X;
                                                int currentY = this.AppWindow.Position.Y;

                                                int newX = currentX + (currentW - w) / 2;
                                                int newY = currentY + (currentH - h) / 2;

                                                this.AppWindow.MoveAndResize(new Windows.Graphics.RectInt32(newX, newY, w, h));
                                            }
                                        }
                                    }
                                    responseBuffer = [];
                                }
                                else
                                {
                                    string responseStr = "";
                                    var overlappedPresenter = this.AppWindow.Presenter as Microsoft.UI.Windowing.OverlappedPresenter;
                                    if (this.AppWindow.Presenter.Kind == Microsoft.UI.Windowing.AppWindowPresenterKind.FullScreen)
                                    {
                                        responseStr = "kiosk";
                                    }
                                    else if (overlappedPresenter != null && overlappedPresenter.State == Microsoft.UI.Windowing.OverlappedPresenterState.Maximized)
                                    {
                                        responseStr = "fullscreen";
                                    }
                                    else
                                    {
                                        int width = this.AppWindow.Size.Width;
                                        int height = this.AppWindow.Size.Height;
                                        int x = this.AppWindow.Position.X;
                                        int y = this.AppWindow.Position.Y;
                                        responseStr = $"{width}:{height}:{x}:{y}";
                                    }

                                    responseBuffer = Encoding.UTF8.GetBytes(responseStr);
                                }
                            }
                            catch (Exception ex)
                            {
                                System.Diagnostics.Debug.WriteLine($"Error during resize operation: {ex}");
                            }
                            finally
                            {
                                resizeTcs.SetResult(responseBuffer);
                            }
                        });

                        byte[] resData = await resizeTcs.Task;
                        (stream, headers) = this.bufferToResponseStream(resData);
                        args.Response = this.environment.CreateWebResourceResponse(stream, 200, "OK", headers);
                    }
                    return;
                } else if (pathname.StartsWith("/open")) {
                    var queryParams = this.parseQueryParams(uri);
                    
                    
                    if (queryParams.TryGetValue("ctx", out string ctxVal) && !string.IsNullOrEmpty(ctxVal))
                    {
                        byte ctxId = byte.Parse(ctxVal);
                        queryParams.TryGetValue("pin", out string pinKey);
                        App.singleton.open(ctxId, pinKey);
                    }

                    (stream, headers) = this.bufferToResponseStream(new byte[] {});
                    args.Response = this.environment.CreateWebResourceResponse(stream, 200, "OK", headers);
                    return;
                } else if (pathname.StartsWith("/focus")) {
                    var queryParams = this.parseQueryParams(uri);
                    using (args.GetDeferral())
                    {
                        int status = 400;
                        string message = "focus needs ?ctx=<id>";
                        if (queryParams.TryGetValue("ctx", out string ctxVal) && byte.TryParse(ctxVal, out byte ctxId))
                        {
                            TaskCompletionSource<int> focused = new(TaskCreationOptions.RunContinuationsAsynchronously);
                            App.dispatcherQueue.TryEnqueue(() =>
                            {
                                try { focused.SetResult(App.singleton.focus(ctxId)); }
                                catch { focused.SetResult(500); }
                            });
                            status = await focused.Task;
                            message = status == 409 ? $"context {ctxId} is not running" : status == 500 ? "could not focus the window" : "";
                        }
                        (stream, headers) = this.bufferToResponseStream(Encoding.UTF8.GetBytes(message));
                        args.Response = this.environment.CreateWebResourceResponse(stream, status, status == 200 ? "OK" : "Error", headers);
                    }
                    return;
                } else if (pathname.StartsWith("/pin") || pathname.StartsWith("/unpin")) {
                    var queryParams = this.parseQueryParams(uri);
                    using (args.GetDeferral())
                    {
                        queryParams.TryGetValue("data", out string data);
                        string key = Pins.KeyOf(data);
                        (int status, string message) = pathname.StartsWith("/pin")
                            ? await Pins.Pin(key)
                            : await Pins.Unpin(key);
                        (stream, headers) = this.bufferToResponseStream(Encoding.UTF8.GetBytes(message));
                        args.Response = this.environment.CreateWebResourceResponse(stream, status, status == 200 ? "OK" : "Error", headers);
                    }
                    return;
                } else if (pathname.StartsWith("/exit")) {
                    this.DispatcherQueue.TryEnqueue(() => this.Close());
                    return;
                }

                await this.bridge.Request(args, pathname);
            };

            coreWebView2.NewWindowRequested += delegate (CoreWebView2 sender, CoreWebView2NewWindowRequestedEventArgs e)
            {
                Uri url = new(e.Uri);
                e.Handled = true;

                // auth windows open in the system browser, like ASWebAuthenticationSession on
                // Apple and Custom Tabs on Android (identity providers refuse embedded
                // webviews); the page answers on fullstacked-auth://, see postAuthResult
                if (url.Query.Contains("auth")) {
                    string query = url.Query.TrimStart('?');
                    if (!query.Contains("native=")) query += "&native=1";
                    if (!query.Contains("callback_scheme=")) query += "&callback_scheme=fullstacked-auth";
                    var native = new UriBuilder(url) { Query = query };
                    _ = Windows.System.Launcher.LaunchUriAsync(native.Uri);
                    return;
                }

                _ = Windows.System.Launcher.LaunchUriAsync(url);
            };

            coreWebView2.Navigate("http://localhost");
        }
        catch (Exception ex)
        {
            System.Diagnostics.Debug.WriteLine($"Error initializing WebView2: {ex}");
        }
    }

    public void onStreamData(uint streamId, byte[] data) => this.bridge.OnStreamData(streamId, data);

        private (IRandomAccessStream, string) bufferToResponseStream(byte[] buffer, string mimeType = "text/plain")
        {
            IRandomAccessStream stream = new MemoryStream(buffer).AsRandomAccessStream();

            string[] headers = [
                "Content-Type: " + mimeType,
                "Content-Length: " + buffer.Length,
                "Cache-Control: no-cache"
            ];

            return (stream, string.Join("\r\n", headers));
        }

        private Dictionary<string, string> parseQueryParams(Uri uri)
        {
            var queryParams = new Dictionary<string, string>();
            string query = uri.Query.TrimStart('?');
            if (!string.IsNullOrEmpty(query))
            {
                foreach (string part in query.Split('&'))
                {
                    string[] kv = part.Split('=');
                    if (kv.Length == 2)
                    {
                        queryParams[kv[0]] = Uri.UnescapeDataString(kv[1]);
                    }
                }
            }
            return queryParams;
        }
    }
}
