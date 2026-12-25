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
            // a JSON string: the query comes from outside the app, never as code
            string json = System.Text.Json.JsonSerializer.Serialize(query);
            _ = this.coreWebView2?.ExecuteScriptAsync(
                "window.postMessage(Object.fromEntries(new URLSearchParams(" + json + ")), \"*\")");
        }

        private static bool hasQueryParam(Uri url, string name)
        {
            foreach (string part in url.Query.TrimStart('?').Split('&'))
            {
                if (part.Split('=')[0] == name) return true;
            }
            return false;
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

        // The browser's ways to print (docs/printing.md), in every frame: the shared
        // print.js (an embedded resource) with this host. window.print() and a frame's
        // own print() are WebView2's: a PDF goes to PDFium, the PDF viewer of WebView2,
        // from a frame of the host's that the page doesn't see
        private static string PrintScript()
        {
            using var stream = typeof(WebView).Assembly.GetManifestResourceStream("print.js");
            using var reader = new StreamReader(stream!);
            return "(" + reader.ReadToEnd() + ")(" + PrintHost + ");";
        }

        private const string PrintHost = """
            (() => {
                // one print at a time; the frame of the last one
                let printing = false;
                let printFrame = null;
                const host = {
                    pdf: async (base64, title) => {
                        if (printing) return;
                        printing = true;
                        let bytes = Uint8Array.from(atob(base64), (c) => c.charCodeAt(0));
                        try {
                            bytes = await forPrinting(bytes, title || document.title || "FullStacked");
                        } catch {}
                        printFrame?.remove();
                        const frame = printFrame = document.createElement("iframe");
                        host.own(frame);
                        frame.style.cssText = "position:fixed;right:0;bottom:0;width:1px;height:1px;border:0;opacity:0;pointer-events:none";
                        frame.onload = () => setTimeout(() => {
                            // Edge's print dialog is a window of its own: the page loses
                            // the focus while it is up and gets it back once it closes
                            // (print() returns at once, no afterprint comes)
                            let open = !document.hasFocus();
                            const done = () => {
                                printing = false;
                                clearTimeout(noDialog);
                                window.removeEventListener("blur", opened);
                                window.removeEventListener("focus", closed);
                            };
                            const opened = () => {
                                open = true;
                                clearTimeout(noDialog);
                            };
                            const closed = () => open && done();
                            const noDialog = setTimeout(done, 10000);
                            window.addEventListener("blur", opened);
                            window.addEventListener("focus", closed);
                            frame.contentWindow?.print();
                        }, 250);
                        frame.src = URL.createObjectURL(new Blob([bytes], { type: "application/pdf" }));
                        document.documentElement.append(frame);
                    },
                };

                // PDFium, the PDF viewer of WebView2, prints a PDF at actual size when its
                // viewer preferences say /PrintScaling /None, and names the job after its
                // title when they say /DisplayDocTitle true: an incremental update at the end
                // of the file writes the catalog (or its viewer preferences) again with them,
                // and a document information with the title. A PDF whose catalog it cannot
                // read (encrypted, unusual structure) prints as it is
                async function forPrinting(bytes, title) {
                    const latin1 = (b) => {
                        let text = "";
                        for (let i = 0; i < b.length; i += 0x8000) text += String.fromCharCode(...b.subarray(i, i + 0x8000));
                        return text;
                    };
                    const last = (text, regex) => [...text.matchAll(regex)].at(-1);
                    const text = latin1(bytes);
                    const root = last(text, /\/Root\s+(\d+)\s+(\d+)\s+R/g);
                    const size = last(text, /\/Size\s+(\d+)/g);
                    const startxref = last(text, /startxref\s+(\d+)/g);
                    if (!root || !size || !startxref || /\/Encrypt\b/.test(text)) return bytes;

                    // the dictionary of an object: a plain one, else one in an object stream
                    async function dictionary(num, gen) {
                        const plain = last(text, new RegExp(`(?:^|\\s)${num}\\s+${gen}\\s+obj\\s*(<<[\\s\\S]*?>>)\\s*endobj`, "g"));
                        if (plain) return plain[1];
                        if (gen !== "0") return null;
                        let found = null;
                        for (const stream of text.matchAll(/\d+\s+\d+\s+obj\s*(<<[\s\S]*?>>)\s*stream\r?\n/g)) {
                            const dict = stream[1];
                            const length = dict.match(/\/Length\s+(\d+)(?!\s+\d+\s+R)/)?.[1];
                            const first = Number(dict.match(/\/First\s+(\d+)/)?.[1]);
                            if (!/\/Type\s*\/ObjStm/.test(dict) || !length || !first || /\/DecodeParms/.test(dict)) continue;
                            const start = stream.index + stream[0].length;
                            let data = bytes.subarray(start, start + Number(length));
                            if (/\/Filter\s*\/FlateDecode/.test(dict)) {
                                const inflated = new Blob([data]).stream().pipeThrough(new DecompressionStream("deflate"));
                                data = new Uint8Array(await new Response(inflated).arrayBuffer());
                            } else if (/\/Filter/.test(dict)) continue;
                            const header = latin1(data.subarray(0, first)).trim().split(/\s+/).map(Number);
                            for (let i = 0; i < header.length; i += 2) {
                                if (header[i] !== Number(num)) continue;
                                const end = i + 3 < header.length ? header[i + 3] : data.length - first;
                                found = latin1(data.subarray(first + header[i + 1], first + end)).trim();
                            }
                        }
                        return found?.startsWith("<<") ? found : null;
                    }

                    let [, num, gen] = root;
                    let dict = await dictionary(num, gen);
                    if (!dict) return bytes;
                    const preferences = dict.match(/\/ViewerPreferences\s+(\d+)\s+(\d+)\s+R/);
                    if (preferences) {
                        [, num, gen] = preferences;
                        dict = await dictionary(num, gen);
                        if (!dict) return bytes;
                        dict = "<< /PrintScaling /None /DisplayDocTitle true" + dict.slice(2);
                    } else if (/\/ViewerPreferences\s*<</.test(dict)) {
                        dict = dict.replace(/\/ViewerPreferences\s*<</, "/ViewerPreferences << /PrintScaling /None /DisplayDocTitle true");
                    } else {
                        dict = "<< /ViewerPreferences << /PrintScaling /None /DisplayDocTitle true >>" + dict.slice(2);
                    }
                    // the new entries win over the ones the PDF had
                    dict = dict.replace(/(\/DisplayDocTitle true[\s\S]*?)\/PrintScaling\s*\/\w+/, "$1")
                        .replace(/(\/DisplayDocTitle true[\s\S]*?)\/DisplayDocTitle\s*\w+/, "$1");

                    // the print job is named after the document's title
                    let hex = "";
                    for (let i = 0; i < title.length; i++) hex += title.charCodeAt(i).toString(16).padStart(4, "0");
                    const info = `\n${size[1]} 0 obj\n<< /Title <FEFF${hex}> >>\nendobj\n`;

                    const object = `\n${num} ${gen} obj\n${dict}\nendobj\n`;
                    const offset = (n) => String(n).padStart(10, "0");
                    const xref = bytes.length + object.length + info.length;
                    const update = object + info +
                        `xref\n${num} 1\n${offset(bytes.length + 1)} ${gen.padStart(5, "0")} n \n` +
                        `${size[1]} 1\n${offset(bytes.length + object.length + 1)} 00000 n \n` +
                        `trailer\n<< /Size ${Number(size[1]) + 1} /Root ${root[1]} ${root[2]} R /Info ${size[1]} 0 R /Prev ${startxref[1]} >>\n` +
                        `startxref\n${xref}\n%%EOF\n`;
                    const result = new Uint8Array(bytes.length + update.length);
                    result.set(bytes);
                    result.set(Uint8Array.from(update, (c) => c.charCodeAt(0)), bytes.length);
                    return result;
                }

                return host;
            })()
            """;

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
                if (hasQueryParam(url, "auth")) {
                    string query = url.Query.TrimStart('?');
                    if (!hasQueryParam(url, "native")) query += "&native=1";
                    if (!hasQueryParam(url, "callback_scheme")) query += "&callback_scheme=fullstacked-auth";
                    var native = new UriBuilder(url) { Query = query };
                    App.Singleton.authCtx = this.ctx;
                    _ = Windows.System.Launcher.LaunchUriAsync(native.Uri);
                    return;
                }

                _ = Windows.System.Launcher.LaunchUriAsync(url);
            };

            await coreWebView2.AddScriptToExecuteOnDocumentCreatedAsync(PrintScript());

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
