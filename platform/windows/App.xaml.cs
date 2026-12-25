using Microsoft.UI.Dispatching;
using Microsoft.UI.Xaml;
using Microsoft.Windows.AppLifecycle;
using System;
using System.Collections.Generic;
using System.IO;
using System.Threading.Tasks;
using Windows.ApplicationModel.Activation;

namespace FullStacked
{

    public partial class App : Application
    {
        public static Core core;
        public static App singleton;
        public static App Singleton => singleton;
        public static DispatcherQueue dispatcherQueue;
        // the projects root the core starts with (pins live in it, Pins.cs)
        public static string projectsRoot;

        private readonly Dictionary<byte, WebView> webviews = new();
        // webviews is changed on the UI thread, onStreamData reads it from core threads
        private readonly object webviewsLock = new();
        public byte lastActiveCtx;
        // the window whose sign-in page is open in the browser: its answer is for it
        public byte? authCtx;
        private string appDataFolder;
        private string buildFolder;
        private bool isSafeRunning = false;
        private DateTime lastSafeTriggerTime = DateTime.MinValue;

        public App()
        {
            singleton = this;
            this.InitializeComponent();
        }


        protected override async void OnLaunched(Microsoft.UI.Xaml.LaunchActivatedEventArgs args)
        {
            // Single instance: a second launch (e.g. a fullstacked:// deeplink while the
            // app runs) hands its activation to the running instance and exits.
            AppActivationArguments activation = AppInstance.GetCurrent().GetActivatedEventArgs();
            AppInstance mainInstance = AppInstance.FindOrRegisterForKey("main");
            if (!mainInstance.IsCurrent)
            {
                // started by the user's click, this process may come to the front: the
                // running one, which shows the window, may only with its leave
                AllowSetForegroundWindow(mainInstance.ProcessId);
                await mainInstance.RedirectActivationToAsync(activation);
                System.Diagnostics.Process.GetCurrentProcess().Kill();
                return;
            }
            mainInstance.Activated += onActivated;

            dispatcherQueue = DispatcherQueue.GetForCurrentThread();

            core = new(new Core.CoreCallbackDelegate(onStreamData));

            // AppData
            string localAppData = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData);
            appDataFolder = Path.Combine(localAppData, "fullstacked");
            if (!Directory.Exists(appDataFolder))
            {
                Directory.CreateDirectory(appDataFolder);
            }

            projectsRoot = appDataFolder;
            buildFolder = Path.Combine(Windows.ApplicationModel.Package.Current.InstalledPath, "out");

            byte mainCtx = core.start(appDataFolder, buildFolder);
            this.open(mainCtx);

            this.openProtocolUri(activation);

            // the jump list follows the pins (added or removed while the app
            // was closed, from the shell or the cloud client)
            _ = Pins.UpdateJumpList();
        }

        [System.Runtime.InteropServices.DllImport("user32.dll")]
        private static extern bool AllowSetForegroundWindow(uint processId);

        // Activation redirected from another launch of the app
        private void onActivated(object sender, AppActivationArguments activation)
        {
            this.openProtocolUri(activation);
        }

        // fullstacked-auth:// carries auth results, every other fullstacked:// link is a deeplink.
        // A jump list entry of a pinned project launches the app with its link as argument.
        private void openProtocolUri(AppActivationArguments activation)
        {
            if (activation.Kind == ExtendedActivationKind.Launch &&
                activation.Data is ILaunchActivatedEventArgs launchArgs &&
                launchArgs.Arguments != null &&
                launchArgs.Arguments.Trim().Trim('"').StartsWith("fullstacked:"))
            {
                this.deepLink(launchArgs.Arguments.Trim().Trim('"'));
                return;
            }

            if (activation.Kind != ExtendedActivationKind.Protocol ||
                activation.Data is not IProtocolActivatedEventArgs protocolArgs)
            {
                return;
            }

            Uri uri = protocolArgs.Uri;
            if (uri.Scheme == "fullstacked-auth")
            {
                this.authResult(uri.Query.TrimStart('?'));
            }
            else
            {
                this.deepLink(uri.AbsoluteUri);
            }
        }

        // The answer of the sign-in page, for the window that opened it, which comes back in
        // front of the browser. Any other (nothing asked, or its window is closed) is dropped.
        private void authResult(string query)
        {
            if (dispatcherQueue != null && !dispatcherQueue.HasThreadAccess)
            {
                dispatcherQueue.TryEnqueue(() => authResult(query));
                return;
            }

            byte? ctx = this.authCtx;
            this.authCtx = null;
            if (ctx.HasValue && this.webviews.TryGetValue(ctx.Value, out WebView webview))
            {
                webview.postAuthResult(query);
                webview.BringToFront();
            }
        }

        // A deeplink comes from the outside: the core gives it to one main
        // context, the one whose deeplink plugin claims it (its page focuses
        // what it shows). When no main context may take it (-1), or every one
        // declined it (Core.onOpenWindowCore), a main window starts, as at
        // launch (the shell, or the project of initialDirectory), and gets the
        // link. A window still opening (a cold start) takes it itself.
        public void deepLink(string url)
        {
            if (dispatcherQueue != null && !dispatcherQueue.HasThreadAccess)
            {
                dispatcherQueue.TryEnqueue(() => deepLink(url));
                return;
            }

            if (core.openURL(url) == -1)
            {
                this.openMainWindow(url);
            }
        }

        public void openMainWindow(string url)
        {
            if (dispatcherQueue != null && !dispatcherQueue.HasThreadAccess)
            {
                dispatcherQueue.TryEnqueue(() => openMainWindow(url));
                return;
            }

            byte mainCtx = core.start(appDataFolder, buildFolder);
            this.open(mainCtx);
            core.deepLink(mainCtx, url);
        }

        public void Safe()
        {
            if (dispatcherQueue != null && !dispatcherQueue.HasThreadAccess)
            {
                dispatcherQueue.TryEnqueue(() => Safe());
                return;
            }

            if (isSafeRunning) return;
            if (DateTime.UtcNow - lastSafeTriggerTime < TimeSpan.FromSeconds(1)) return;
            lastSafeTriggerTime = DateTime.UtcNow;
            isSafeRunning = true;
            try
            {
                var activeWebviews = new List<WebView>(this.webviews.Values);

                byte safeCtx = core.startSafe(appDataFolder, buildFolder);
                this.open(safeCtx);

                foreach (var wv in activeWebviews)
                {
                    if (wv.GetCtx() == safeCtx) continue;
                    try
                    {
                        core.stop(wv.GetCtx());
                    }
                    catch { }
                    try
                    {
                        wv.Close();
                    }
                    catch { }
                }

                if (this.webviews.TryGetValue(safeCtx, out var safeWebview))
                {
                    safeWebview.Activate();
                }
            }
            finally
            {
                isSafeRunning = false;
            }
        }

        // A window for ctx. A project started from its pin (pinKey, see
        // fullstacked.open in the lib) gets the pin's name, icon and taskbar
        // identity.
        public void open(byte ctx, string pinKey = null)
        {
            if (dispatcherQueue != null && !dispatcherQueue.HasThreadAccess)
            {
                dispatcherQueue.TryEnqueue(() => open(ctx, pinKey));
                return;
            }

            if (this.webviews.ContainsKey(ctx))
            {
                return;
            }

            WebView webview = new(ctx, Pins.Read(pinKey));
            lock (this.webviewsLock)
            {
                this.webviews.Add(ctx, webview);
            }
            // the context ends with its window, like the other platforms: its streams
            // (sockets, fetches, tunnels...) would keep running for no page. Off the
            // UI thread, closing a socket can wait on the network.
            webview.Closed += delegate (object sender, WindowEventArgs args)
            {
                lock (this.webviewsLock)
                {
                    this.webviews.Remove(ctx);
                }
                Task.Run(() => core.stop(ctx));
            };
        }

        // GET /focus: the window of ctx to the front, restored if minimized. A
        // running context without a window gets one, as on /open. 409 for a
        // context that isn't running: never another window. On the UI thread.
        public int focus(byte ctx)
        {
            if (this.webviews.TryGetValue(ctx, out WebView webview))
            {
                webview.BringToFront();
                return 200;
            }
            if (!core.check(ctx))
            {
                return 409;
            }
            this.open(ctx);
            return 200;
        }

        // called from core threads, the webview batches chunks for the UI thread.
        // Data of a context without a window (closed, exiting, run with --no-open) is
        // dropped: opening a window for it spawned stray windows.
        private void onStreamData(byte ctx, uint streamId, byte[] data)
        {
            WebView webview;
            lock (this.webviewsLock)
            {
                this.webviews.TryGetValue(ctx, out webview);
            }

            webview?.onStreamData(streamId, data);
        }



    }


}
