#include "./qt.h"
#include "./bridge.h"
#include "../app.h"
#include "../core.h"
#include "../utils.h"
#include "../../bin/print_js.h"
#include <QBuffer>
#include <QByteArray>
#include <QCloseEvent>
#include <QCoreApplication>
#include <QDesktopServices>
#include <QGuiApplication>
#include <QTimer>
#include <QIcon>
#include <QKeyEvent>
#include <QKeySequence>
#include <QPageLayout>
#include <QPageSize>
#include <QPainter>
#include <QPalette>
#include <QPdfDocument>
#include <QProcess>
#include <QPointer>
#include <QPrintDialog>
#include <QScreen>
#include <QShortcut>
#include <QStyleHints>
#include <QThread>
#include <QUrl>
#include <QUrlQuery>
#include <QWebEngineFullScreenRequest>
#include <QWebEnginePage>
#include <QWebEngineProfile>
#include <QWebEngineScript>
#include <QWebEngineScriptCollection>
#include <QWebEngineSettings>
#include <iostream>
#include <sstream>

static void openExternalUrl(const QUrl &url) {
    if (!QDesktopServices::openUrl(url)) {
        std::string cmd =
            "xdg-open '" + url.toString().toStdString() + "' 2>/dev/null &";
        system(cmd.c_str());
    }
}

SchemeHandler *SchemeHandler::instance = nullptr;

SchemeHandler::SchemeHandler(QObject *parent)
    : QWebEngineUrlSchemeHandler(parent) {
    SchemeHandler::instance = this;
}

void SchemeHandler::requestStarted(QWebEngineUrlRequestJob *job) {
    QUrl url = job->requestUrl();
    QString host = url.host();
    QtWindow *win = nullptr;

    if (host.startsWith("ctx-")) {
        uint8_t targetCtx = static_cast<uint8_t>(host.mid(4).toUInt());
        if (App::instance) {
            auto it = App::instance->activeWindows.find(targetCtx);
            if (it != App::instance->activeWindows.end()) {
                win = static_cast<QtWindow *>(it->second);
            }
        }
    }

    if (!win && App::instance && !App::instance->activeWindows.empty()) {
        win = static_cast<QtWindow *>(
            App::instance->activeWindows.begin()->second);
    }

    if (win) {
        win->handleSchemeRequest(job);
    } else {
        job->fail(QWebEngineUrlRequestJob::UrlNotFound);
    }
}

// where a frame's document printDocument prints is served, on the page's
// origin: its relative URLs and the page's files resolve as in the frame
static const QString PRINT_DOCUMENT_PATH = QStringLiteral("/.fullstacked/print");

// The system's light or dark setting: Qt's, else GNOME's (Qt without a
// desktop platform theme reports none); light when there is none
static bool systemPrefersDark() {
#if QT_VERSION >= QT_VERSION_CHECK(6, 5, 0)
    Qt::ColorScheme scheme = QGuiApplication::styleHints()->colorScheme();
    if (scheme != Qt::ColorScheme::Unknown) {
        return scheme == Qt::ColorScheme::Dark;
    }
#endif
    QProcess gsettings;
    gsettings.start("gsettings",
                    {"get", "org.gnome.desktop.interface", "color-scheme"});
    if (!gsettings.waitForFinished(500)) {
        gsettings.kill();
        return false;
    }
    return gsettings.readAllStandardOutput().contains("prefer-dark");
}

QtWebEnginePage::QtWebEnginePage(QWebEngineProfile *profile, QObject *parent,
                                 QtWindow *win)
    : QWebEnginePage(profile, parent), window(win) {
}

QWebEnginePage *QtWebEnginePage::createWindow(WebWindowType type) {
    auto *authWin =
        new AuthWindow(window, window ? window->getQMainWindow() : nullptr);
    authWin->show();
    return authWin->authView->page();
}

bool QtWebEnginePage::acceptNavigationRequest(const QUrl &url,
                                              NavigationType type,
                                              bool isMainFrame) {
    QString scheme = url.scheme();
    QString host = url.host();

    if (scheme == "fs" || host == "localhost" || host == "127.0.0.1" ||
        host.startsWith("ctx-") || scheme == "data" || scheme == "about" ||
        scheme == "blob") {
        return QWebEnginePage::acceptNavigationRequest(url, type, isMainFrame);
    }

    openExternalUrl(url);
    return false;
}

AuthWindow::AuthWindow(QtWindow *pOpener, QWidget *parent)
    : QMainWindow(parent), opener(pOpener), resolved(false), isAuthFlow(false) {
    setWindowTitle("Authentication");
    resize(500, 600);

    if (parent) {
        move(parent->x() + (parent->width() - 500) / 2,
             parent->y() + (parent->height() - 600) / 2);
    }

    authView = new QWebEngineView(this);
    auto *profile = QWebEngineProfile::defaultProfile();
    auto *page = new AuthWebEnginePage(profile, authView, this);

    page->settings()->setAttribute(QWebEngineSettings::JavascriptEnabled, true);
    page->settings()->setAttribute(QWebEngineSettings::LocalStorageEnabled,
                                   true);
    page->settings()->setAttribute(
        QWebEngineSettings::LocalContentCanAccessRemoteUrls, true);
    page->settings()->setAttribute(QWebEngineSettings::WebGLEnabled, true);
    page->settings()->setAttribute(
        QWebEngineSettings::Accelerated2dCanvasEnabled, true);

    // the page may answer on fullstacked-auth:// on its own, not only from a
    // click on it (a redirect after the user signed in)
    page->settings()->setUnknownUrlSchemePolicy(
        QWebEngineSettings::AllowAllUnknownUrlSchemes);

    // Inject opener polyfill so popup can communicate via postMessage
    QWebEngineScript script;
    QString openerJs =
        "window.opener = {\n"
        "    postMessage: function(data) {\n"
        "        var q = (data && typeof data === 'object') ? "
        "new URLSearchParams(data).toString() : String(data);\n"
        "        location.href = 'fullstacked-auth://auth?' + q;\n"
        "    }\n"
        "};\n";
    script.setSourceCode(openerJs);
    script.setName("auth_opener.js");
    script.setWorldId(QWebEngineScript::MainWorld);
    script.setInjectionPoint(QWebEngineScript::DocumentCreation);
    script.setRunsOnSubFrames(true);
    page->scripts().insert(script);

    QObject::connect(page, &QWebEnginePage::windowCloseRequested,
                     [this]() { close(); });

    authView->setPage(page);
    setCentralWidget(authView);
}

AuthWindow::~AuthWindow() {
    cancel();
}

// One sign-in at a time: the next one closes the window of the one before.
void AuthWindow::startAuthFlow() {
    if (isAuthFlow) return;
    isAuthFlow = true;
    if (!opener) return;
    AuthWindow *previous = opener->authWindow;
    opener->authWindow = this;
    if (previous) {
        previous->resolved = true;
        previous->close();
    }
}

// Tells the page its sign-in was given up. A window that only opened a link in
// the browser has none.
void AuthWindow::cancel() {
    if (resolved || !isAuthFlow || !opener) return;
    resolved = true;
    opener->evaluateJavaScript(
        "window.postMessage(new Error(`Authentication Canceled`), \"*\");");
}

void AuthWindow::handleAuthResult(const QString &query) {
    if (resolved) return;
    resolved = true;
    if (opener) {
        opener->evaluateJavaScript(
            "window.postMessage(Object.fromEntries(new URLSearchParams(" +
            jsString(query.toStdString()) + ")), \"*\");");
    }
    close();
    deleteLater();
}

void AuthWindow::handleAuthError(const QString &error) {
    if (resolved) return;
    resolved = true;
    if (opener) {
        opener->evaluateJavaScript("window.postMessage(new Error(" +
                                   jsString(error.toStdString()) +
                                   "), \"*\");");
    }
    close();
    deleteLater();
}

void AuthWindow::closeEvent(QCloseEvent *event) {
    cancel();
    QMainWindow::closeEvent(event);
    deleteLater();
}

AuthWebEnginePage::AuthWebEnginePage(QWebEngineProfile *profile,
                                     QObject *parent, AuthWindow *win)
    : QWebEnginePage(profile, parent), authWin(win) {
}

bool AuthWebEnginePage::acceptNavigationRequest(const QUrl &url,
                                                NavigationType type,
                                                bool isMainFrame) {
    QString scheme = url.scheme();
    QUrlQuery query(url);

    // Auth results: fullstacked-auth://auth?... fullstacked:// links are
    // deeplinks.
    if (scheme == "fullstacked-auth" || scheme == "fullstacked-ctx" ||
        scheme == "fullstacked-native") {
        if (authWin) {
            authWin->handleAuthResult(url.query(QUrl::FullyEncoded));
        }
        return false;
    }
    if (scheme == "fullstacked") {
        App::instance->deepLink(url.toString().toStdString());
        return false;
    }

    if ((url.host() == "localhost" || url.host() == "127.0.0.1") &&
        (query.hasQueryItem("code") || query.hasQueryItem("token") ||
         query.hasQueryItem("access_token"))) {
        if (authWin) {
            authWin->handleAuthResult(url.query(QUrl::FullyEncoded));
        }
        return false;
    }

    if (query.hasQueryItem("auth")) {
        if (authWin) authWin->startAuthFlow();
        if (!query.hasQueryItem("native")) {
            QUrl nativeUrl = url;
            query.addQueryItem("native", "1");
            // answer on fullstacked-auth://, fullstacked:// carries deeplinks
            query.addQueryItem("callback_scheme", "fullstacked-auth");
            nativeUrl.setQuery(query);
            setUrl(nativeUrl);
            return false;
        }
    } else if (authWin && !authWin->isAuthFlow && scheme != "about" &&
               scheme != "data" && scheme != "blob") {
        openExternalUrl(url);
        authWin->close();
        return false;
    }

    return QWebEnginePage::acceptNavigationRequest(url, type, isMainFrame);
}

void QtGUI::runOnMain(std::function<void()> task) {
    QMetaObject::invokeMethod(qApp, std::move(task), Qt::QueuedConnection);
}

int QtGUI::run(int &argc, char **argv, std::function<void()> onReady,
               std::function<void(const std::string &)> onDeepLink) {
    QByteArray existingFlags = qgetenv("QTWEBENGINE_CHROMIUM_FLAGS");
    if (existingFlags.isEmpty()) {
        qputenv("QTWEBENGINE_CHROMIUM_FLAGS", "--no-sandbox "
                                              "--disable-dev-shm-usage "
                                              "--disable-gpu-compositing "
                                              "--ignore-gpu-blocklist "
                                              "--ignore-gpu-blacklist "
                                              "--enable-webgl");
    } else {
        if (!existingFlags.contains("ignore-gpu-blocklist")) {
            existingFlags +=
                " --ignore-gpu-blocklist --ignore-gpu-blacklist --enable-webgl";
            qputenv("QTWEBENGINE_CHROMIUM_FLAGS", existingFlags);
        }
    }

    QCoreApplication::setAttribute(Qt::AA_ShareOpenGLContexts);

    QWebEngineUrlScheme scheme("fs");
    scheme.setSyntax(QWebEngineUrlScheme::Syntax::HostAndPort);
    scheme.setDefaultPort(80);
    QWebEngineUrlScheme::Flags schemeFlags =
        QWebEngineUrlScheme::SecureScheme |
        QWebEngineUrlScheme::LocalAccessAllowed |
        QWebEngineUrlScheme::ViewSourceAllowed |
        QWebEngineUrlScheme::ContentSecurityPolicyIgnored |
        QWebEngineUrlScheme::CorsEnabled;
#if QT_VERSION >= QT_VERSION_CHECK(6, 6, 0)
    // Qt < 6.6 (Ubuntu 24.04 ships 6.4) has no FetchApiAllowed
    schemeFlags |= QWebEngineUrlScheme::FetchApiAllowed;
#endif
    scheme.setFlags(schemeFlags);
    QWebEngineUrlScheme::registerScheme(scheme);

    app = new QApplication(argc, argv);
    // Wayland matches windows to org.fullstacked.desktop and its hicolor
    // theme icon (utils.cpp)
    QGuiApplication::setDesktopFileName(QStringLiteral("org.fullstacked"));
    app->setWindowIcon(QIcon::fromTheme(QStringLiteral("org.fullstacked")));

    // Single instance: a second launch forwards its fullstacked:// deeplinks
    // to the running app over a local socket and exits.
    const QString instanceName = QStringLiteral("org.fullstacked");
    QLocalSocket runningInstance;
    runningInstance.connectToServer(instanceName);
    if (runningInstance.waitForConnected(300)) {
        for (int i = 1; i < argc; i++) {
            std::string arg(argv[i]);
            if (arg.rfind("fullstacked", 0) == 0) {
                runningInstance.write(QByteArray::fromStdString(arg + "\n"));
            }
        }
        runningInstance.flush();
        runningInstance.waitForBytesWritten(1000);
        runningInstance.disconnectFromServer();
        return 0;
    }
    QLocalServer::removeServer(instanceName);
    instanceServer = new QLocalServer(app);
    instanceServer->listen(instanceName);
    QObject::connect(
        instanceServer, &QLocalServer::newConnection, [this, onDeepLink]() {
            QLocalSocket *client = instanceServer->nextPendingConnection();
            QObject::connect(
                client, &QLocalSocket::readyRead, [client, onDeepLink]() {
                    while (client->canReadLine()) {
                        std::string url =
                            client->readLine().trimmed().toStdString();
                        if (!url.empty()) {
                            onDeepLink(url);
                        }
                    }
                });
            QObject::connect(client, &QLocalSocket::disconnected, client,
                             &QObject::deleteLater);
        });

    schemeHandler = new SchemeHandler(app);
    QWebEngineProfile::defaultProfile()->installUrlSchemeHandler("fs",
                                                                 schemeHandler);
    Core::setPlatform("linux", QtBridge::binaryCalls);

    QTimer::singleShot(0, onReady);
    return app->exec();
}

Window *QtGUI::createWindow(uint8_t ctx) {
    return new QtWindow(ctx);
}

QtWindow::QtWindow(uint8_t pCtx) {
    ctx = pCtx;
    init();
}

QtWindow::~QtWindow() {
    close();
}

static const char *s_qwebchannel_js =
    "var QWebChannelMessageTypes = { signal: 1, propertyUpdate: 2, init: 3, "
    "idle: 4, typeDebug: 5, invokeMethod: 6, connectToSignal: 7, "
    "disconnectFromSignal: 8, setProperty: 9, response: 10 };\n"
    "var QWebChannel = function(transport, initCallback) {\n"
    "    if (typeof transport !== 'object' || typeof transport.send !== "
    "'function') {\n"
    "        return;\n"
    "    }\n"
    "    var channel = this;\n"
    "    this.transport = transport;\n"
    "    this.send = function(data) { "
    "channel.transport.send(JSON.stringify(data)); };\n"
    "    this.execCallbacks = {};\n"
    "    this.execId = 0;\n"
    "    this.objects = {};\n"
    "    this.handleSignal = function(message) {\n"
    "        var object = channel.objects[message.object];\n"
    "        if (object) object.signalEmitted(message.signal, message.args);\n"
    "    };\n"
    "    this.handleResponse = function(message) {\n"
    "        if (!message.hasOwnProperty('id')) return;\n"
    "        if (channel.execCallbacks[message.id]) {\n"
    "            channel.execCallbacks[message.id](message.data);\n"
    "            delete channel.execCallbacks[message.id];\n"
    "        }\n"
    "    };\n"
    "    this.handlePropertyUpdate = function(message) {\n"
    "        for (var i in message.data) {\n"
    "            var data = message.data[i];\n"
    "            var object = channel.objects[data.object];\n"
    "            if (object) object.propertyUpdate(data.signals, "
    "data.properties);\n"
    "        }\n"
    "    };\n"
    "    this.transport.onmessage = function(message) {\n"
    "        var data = typeof message.data === 'string' ? "
    "JSON.parse(message.data) : message.data;\n"
    "        switch (data.type) {\n"
    "            case QWebChannelMessageTypes.signal: "
    "channel.handleSignal(data); break;\n"
    "            case QWebChannelMessageTypes.response: "
    "channel.handleResponse(data); break;\n"
    "            case QWebChannelMessageTypes.propertyUpdate: "
    "channel.handlePropertyUpdate(data); break;\n"
    "        }\n"
    "    };\n"
    "    this.exec = function(data, callback) {\n"
    "        var id = ++channel.execId;\n"
    "        data.id = id;\n"
    "        if (callback) {\n"
    "            channel.execCallbacks[id] = callback;\n"
    "        }\n"
    "        channel.send(data);\n"
    "    };\n"
    "    this.exec({ type: QWebChannelMessageTypes.init }, function(data) {\n"
    "        for (var objectName in data) {\n"
    "            var objectInfo = data[objectName];\n"
    "            var object = new QObject(objectName, objectInfo, channel);\n"
    "            channel.objects[objectName] = object;\n"
    "        }\n"
    "        if (initCallback) initCallback(channel);\n"
    "    });\n"
    "};\n"
    "function QObject(name, data, webChannel) {\n"
    "    this.__objectName__ = name;\n"
    "    var self = this;\n"
    "    if (data && data.methods) {\n"
    "        data.methods.forEach(function(method) {\n"
    "            var methodName = method[0];\n"
    "            var methodIdx = method[1];\n"
    "            self[methodName] = function() {\n"
    "                var args = Array.prototype.slice.call(arguments);\n"
    "                var callback;\n"
    "                if (args.length > 0 && typeof args[args.length - 1] === "
    "'function') {\n"
    "                    callback = args.pop();\n"
    "                }\n"
    "                webChannel.exec({\n"
    "                    type: QWebChannelMessageTypes.invokeMethod,\n"
    "                    object: self.__objectName__,\n"
    "                    method: methodIdx,\n"
    "                    args: args\n"
    "                }, callback);\n"
    "            };\n"
    "        });\n"
    "    }\n"
    "}\n"
    "window._pendingBridge = window._pendingBridge || [];\n"
    "window.bridge = window.bridge || {\n"
    "    postMessage: function(msg, cb) {\n"
    "        window._pendingBridge.push([msg, cb]);\n"
    "    }\n"
    "};\n"
    "(function initChannel() {\n"
    "    if (typeof qt !== 'undefined' && qt.webChannelTransport) {\n"
    "        new QWebChannel(qt.webChannelTransport, function(channel) {\n"
    "            window.bridge = channel.objects.bridge;\n"
    "            while (window._pendingBridge && window._pendingBridge.length) "
    "{\n"
    "                "
    "window.bridge.postMessage.apply(window.bridge, "
    "window._pendingBridge.shift());\n"
    "            }\n"
    "        });\n"
    "    } else {\n"
    "        setTimeout(initChannel, 5);\n"
    "    }\n"
    "})();\n";

class SafeKeyFilter : public QObject {
    public:
        SafeKeyFilter(QObject *parent = nullptr) : QObject(parent) {
        }
        ~SafeKeyFilter() override {
            if (qApp) {
                qApp->removeEventFilter(this);
            }
        }

    protected:
        bool eventFilter(QObject *obj, QEvent *event) override {
            if (event->type() == QEvent::KeyPress ||
                event->type() == QEvent::ShortcutOverride) {
                auto *keyEvent = static_cast<QKeyEvent *>(event);
                if (keyEvent->key() == Qt::Key_T) {
                    auto mods = keyEvent->modifiers();
                    bool isShift = (mods & Qt::ShiftModifier) != 0;
                    bool isCtrlOrMeta =
                        (mods & (Qt::ControlModifier | Qt::MetaModifier)) != 0;
                    if (isShift && isCtrlOrMeta) {
                        if (event->type() == QEvent::ShortcutOverride) {
                            event->accept();
                            return true;
                        }
                        if (App::instance) {
                            App::instance->safeTrigger();
                        }
                        return true;
                    }
                }
            }
            return QObject::eventFilter(obj, event);
        }
};

// A move fires no resize in the page: tell it, so it saves the window's frame
// (parentWindow) and a reload keeps the position. Wayland gives windows no
// position, so this only ever fires on X11.
class MoveFilter : public QObject {
    public:
        MoveFilter(QtWindow *window, QObject *parent)
            : QObject(parent), window(window) {
        }

    protected:
        bool eventFilter(QObject *obj, QEvent *event) override {
            if (event->type() == QEvent::Move) {
                window->evaluateJavaScript(
                    "dispatchEvent(new Event(\"fullstacked-window-move\"))");
            }
            return QObject::eventFilter(obj, event);
        }

    private:
        QtWindow *window;
};

void QtWindow::init() {
    windowQt = new QMainWindow();
    windowQt->installEventFilter(new MoveFilter(this, windowQt));
    windowQt->setWindowTitle("FullStacked");
    windowQt->resize(800, 600);
    // links claimed alike go to the window focused last
    QObject::connect(qApp, &QGuiApplication::focusWindowChanged, windowQt,
                     [this](QWindow *focused) {
                         if (focused && windowQt &&
                             focused == windowQt->windowHandle()) {
                             Core::focused(ctx);
                         }
                     });

    auto *shortcutCtrl =
        new QShortcut(QKeySequence(Qt::CTRL | Qt::SHIFT | Qt::Key_T), windowQt);
    shortcutCtrl->setContext(Qt::ApplicationShortcut);
    QObject::connect(shortcutCtrl, &QShortcut::activated, []() {
        if (App::instance) {
            App::instance->safeTrigger();
        }
    });

    auto *shortcutMeta =
        new QShortcut(QKeySequence(Qt::META | Qt::SHIFT | Qt::Key_T), windowQt);
    shortcutMeta->setContext(Qt::ApplicationShortcut);
    QObject::connect(shortcutMeta, &QShortcut::activated, []() {
        if (App::instance) {
            App::instance->safeTrigger();
        }
    });

    auto *keyFilter = new SafeKeyFilter(windowQt);
    windowQt->installEventFilter(keyFilter);
    if (qApp) {
        qApp->installEventFilter(keyFilter);
    }

    webEngineView = new QWebEngineView(windowQt);
    webEngineView->installEventFilter(keyFilter);

    auto *profile = QWebEngineProfile::defaultProfile();

    QWebEngineScript script;
    script.setSourceCode(QString::fromUtf8(s_qwebchannel_js));
    script.setName("qwebchannel.js");
    script.setWorldId(QWebEngineScript::MainWorld);
    script.setInjectionPoint(QWebEngineScript::DocumentCreation);
    script.setRunsOnSubFrames(true);
    profile->scripts()->insert(script);

    // Until the page paints, the window and the webview show the system's
    // background (light or dark), never a white page: the core holds the
    // page's scripts until its first frame
    // (core/internal/router/first-paint.go)
    bool dark = systemPrefersDark();
    QColor background = dark ? QColor(Qt::black) : QColor(Qt::white);
    QPalette palette = windowQt->palette();
    palette.setColor(QPalette::Window, background);
    windowQt->setPalette(palette);
    windowQt->setAutoFillBackground(true);

    auto *page = new QtWebEnginePage(profile, webEngineView, this);
    page->setBackgroundColor(background);
    page->settings()->setAttribute(
        QWebEngineSettings::LocalContentCanAccessRemoteUrls, true);
    page->settings()->setAttribute(
        QWebEngineSettings::LocalContentCanAccessFileUrls, true);
    page->settings()->setAttribute(QWebEngineSettings::LocalStorageEnabled,
                                   true);
    page->settings()->setAttribute(QWebEngineSettings::JavascriptEnabled, true);
    page->settings()->setAttribute(QWebEngineSettings::WebGLEnabled, true);
    page->settings()->setAttribute(
        QWebEngineSettings::Accelerated2dCanvasEnabled, true);
    // A page's fullscreen element (a <video>'s fullscreen button,
    // requestFullscreen()) takes the whole screen, as in a browser: off by
    // default in Qt WebEngine, and the window has to follow it
    page->settings()->setAttribute(QWebEngineSettings::FullScreenSupportEnabled,
                                   true);
    QObject::connect(
        page, &QWebEnginePage::fullScreenRequested, windowQt,
        [this](QWebEngineFullScreenRequest request) {
            request.accept();
            if (request.toggleOn()) {
                if (windowQt->isFullScreen()) return;
                stateBeforeElementFullscreen = windowQt->windowState();
                windowQt->showFullScreen();
            } else if (stateBeforeElementFullscreen) {
                windowQt->setWindowState(*stateBeforeElementFullscreen);
                stateBeforeElementFullscreen.reset();
            }
        });
    webEngineView->setPage(page);
    // window.print() opens the system's print dialog, as in a browser:
    // Qt WebEngine leaves it to the app
    QObject::connect(webEngineView, &QWebEngineView::printRequested, windowQt,
                     [this]() { print(); });
    QObject::connect(webEngineView, &QWebEngineView::printFinished, windowQt,
                     [this](bool) { printer.reset(); });

    bridge = new QtBridge(ctx, page);
    // the browser's ways to print (docs/printing.md), in every frame:
    // window.print() is Qt WebEngine's (printRequested), a PDF and a frame's
    // document come here
    QWebEngineScript printScript;
    printScript.setSourceCode(QStringLiteral("(") + QString::fromUtf8(s_print_js) + QStringLiteral(R"JS()((() => {
    // the channel's bridge replaces the shim of qwebchannel.js once it is up
    const bridge = async () => {
        while (!window.bridge?.printDocument) await new Promise((resolve) => setTimeout(resolve, 5));
        return window.bridge;
    };
    return {
        pdf: async (pdf, title) => (await bridge()).printPdf(pdf, title),
        document: async (html, title) => (await bridge()).printDocument(html, title),
    };
})());
)JS"));
    printScript.setName("print.js");
    printScript.setWorldId(QWebEngineScript::MainWorld);
    printScript.setInjectionPoint(QWebEngineScript::DocumentCreation);
    printScript.setRunsOnSubFrames(true);
    page->scripts().insert(printScript);
    // out of the channel's call: the dialog runs its own event loop
    bridge->onPrintPdf = [this](const QByteArray &data, const QString &title) {
        QTimer::singleShot(0, windowQt, [this, data, title]() { printPdf(data, title); });
    };
    bridge->onPrintDocument = [this](const QString &html, const QString &title) {
        QTimer::singleShot(0, windowQt, [this, html, title]() { printDocument(html, title); });
    };

    QObject::connect(windowQt, &QMainWindow::destroyed, [this]() { close(); });

    QUrl url = QUrl(QString("fs://ctx-%1/index.html").arg(ctx));
    webEngineView->load(url);

    windowQt->setCentralWidget(webEngineView);
    // shown once the event loop runs: the pin's app id, given right after
    // (setPin), is read when the window first shows
    QTimer::singleShot(0, windowQt, [this]() { showWindow(); });
}

// Qt gives a window the app id (Wayland) of the application's desktop file
// name, read when the window first shows: the pin's for the window of a
// pinned project, its own entry in the dock with the pin's icon (as GTK
// does per window), then FullStacked's again for the others. X11 has one
// WM_CLASS per application in Qt: the window stays under FullStacked.
void QtWindow::showWindow() {
    if (!windowQt || windowQt->isVisible()) return;
    if (pinAppId.empty()) {
        windowQt->show();
        return;
    }
    const QString appDesktopFileName = QGuiApplication::desktopFileName();
    QGuiApplication::setDesktopFileName(QString::fromStdString(pinAppId));
    windowQt->show();
    QGuiApplication::setDesktopFileName(appDesktopFileName);
}

void QtWindow::handleSchemeRequest(QWebEngineUrlRequestJob *job) {
    QUrl url = job->requestUrl();
    QString path = url.path();
    if (path.isEmpty()) {
        path = "/";
    }

    // the document printDocument prints
    if (path == PRINT_DOCUMENT_PATH) {
        // the job's: deleted with it
        auto *buffer = new QBuffer(job);
        buffer->setData(printHtml);
        buffer->open(QIODevice::ReadOnly);
        job->reply("text/html", buffer);
        return;
    }

    if (path == "/exit") {
        QTimer::singleShot(0, [this]() { close(); });
        auto *buffer = new QBuffer();
        buffer->open(QIODevice::ReadOnly);
        job->reply("text/plain", buffer);
        return;
    }

    if (path == "/resize") {
        QUrlQuery query(url);
        if (query.hasQueryItem("size")) {
            std::string sizeVal = query.queryItemValue("size").toStdString();
            if (windowQt) {
                QMetaObject::invokeMethod(
                    windowQt, [this, sizeVal]() { resize(sizeVal); },
                    Qt::QueuedConnection);
            }
            auto *buffer = new QBuffer();
            buffer->open(QIODevice::ReadOnly);
            job->reply("text/plain", buffer);
        } else {
            std::string sizeStr = getSize();
            auto *buffer = new QBuffer();
            buffer->setData(
                QByteArray(sizeStr.data(), static_cast<int>(sizeStr.size())));
            buffer->open(QIODevice::ReadOnly);
            job->reply("text/plain", buffer);
        }
        return;
    }

    if (path.startsWith("/open")) {
        QUrlQuery query(url);
        if (query.hasQueryItem("ctx")) {
            uint8_t targetCtx =
                static_cast<uint8_t>(query.queryItemValue("ctx").toUInt());
            std::string pinKey =
                query.queryItemValue("pin", QUrl::FullyDecoded).toStdString();
            QTimer::singleShot(0, [targetCtx, pinKey]() {
                App::instance->open(targetCtx, pinKey);
            });
        }
        auto *buffer = new QBuffer();
        buffer->open(QIODevice::ReadOnly);
        job->reply("text/plain", buffer);
        return;
    }

    if (path == "/focus" || path == "/pin" || path == "/unpin") {
        QUrlQuery query(url);
        int status = 400;
        std::string message;
        if (path == "/focus") {
            bool ok = false;
            uint target = query.queryItemValue("ctx").toUInt(&ok);
            if (!ok || target > 255) {
                message = "focus needs ?ctx=<id>";
            } else {
                // windows are the UI thread's
                auto focus = [&status, target]() {
                    status = App::instance->focus(static_cast<uint8_t>(target));
                };
                if (QThread::currentThread() == qApp->thread()) {
                    focus();
                } else {
                    QMetaObject::invokeMethod(qApp, focus,
                                              Qt::BlockingQueuedConnection);
                }
                if (status == 409) {
                    message =
                        "context " + std::to_string(target) + " is not running";
                }
            }
        } else {
            std::string key = Pins::keyOf(
                query.queryItemValue("data", QUrl::FullyDecoded).toStdString());
            auto result = path == "/pin"
                              ? Pins::pin(App::instance->rootDir, key)
                              : Pins::unpin(key);
            status = result.first;
            message = result.second;
        }
        if (status != 200) {
            // a scheme handler can't answer another status: the request
            // fails, the page reads it as refused (as the bridge does)
            std::cerr << path.toStdString() << ": " << message << std::endl;
            job->fail(QWebEngineUrlRequestJob::RequestDenied);
            return;
        }
        auto *buffer = new QBuffer(job);
        buffer->setData(
            QByteArray(message.data(), static_cast<int>(message.size())));
        buffer->open(QIODevice::ReadOnly);
        job->reply("text/plain", buffer);
        return;
    }

    if (bridge) {
        bridge->request(job, path);
    } else {
        job->fail(QWebEngineUrlRequestJob::UrlNotFound);
    }
}

// called from core threads, App holds the window while it runs
void QtWindow::onStreamData(uint32_t streamId,
                            const std::vector<uint8_t> &data) {
    if (bridge) bridge->onStreamData(streamId, data);
}

void QtWindow::evaluateJavaScript(const std::string &script) {
    if (!webEngineView) return;
    QMetaObject::invokeMethod(
        webEngineView,
        [this, script]() {
            if (webEngineView && webEngineView->page()) {
                webEngineView->page()->runJavaScript(
                    QString::fromStdString(script));
            }
        },
        Qt::QueuedConnection);
}

void QtWindow::bringToFront(bool reload) {
    if (windowQt) {
        showWindow();
        windowQt->raise();
        windowQt->activateWindow();
        if (reload && webEngineView) {
            webEngineView->reload();
        }
    }
}

void QtWindow::setFullscreen() {
    if (windowQt) {
        windowQt->setWindowState(Qt::WindowFullScreen);
        showWindow();
    }
}

// The pin's name, icon and app id (see showWindow)
void QtWindow::setPin(const PinInfo &pin) {
    if (!windowQt) return;
    windowQt->setWindowTitle(QString::fromStdString(pin.name));
    windowQt->setWindowIcon(QIcon(QString::fromStdString(pin.png(256))));
    pinAppId = pin.appId();
}

void QtWindow::setTitle(const std::string &title) {
    if (windowQt) {
        windowQt->setWindowTitle(QString::fromStdString(title));
    }
}

std::string QtWindow::getSize() {
    if (!windowQt) return "800:600:0:0";
    if (windowQt->isFullScreen()) {
        return "kiosk";
    }
    if (windowQt->isMaximized()) {
        return "fullscreen";
    }
    int w = windowQt->width();
    int h = windowQt->height();
    int x = windowQt->x();
    int y = windowQt->y();
    return std::to_string(w) + ":" + std::to_string(h) + ":" +
           std::to_string(x) + ":" + std::to_string(y);
}

void QtWindow::resize(const std::string &sizeVal) {
    if (!windowQt) return;
    if (sizeVal == "kiosk") {
        windowQt->showFullScreen();
        return;
    }
    if (sizeVal == "fullscreen") {
        if (windowQt->isFullScreen()) {
            windowQt->showNormal();
        }
        windowQt->showMaximized();
        return;
    }
    if (windowQt->isFullScreen() || windowQt->isMaximized()) {
        windowQt->showNormal();
    }
    std::stringstream ss(sizeVal);
    std::string segment;
    std::vector<int> parts;
    while (std::getline(ss, segment, ':')) {
        try {
            parts.push_back(std::stoi(segment));
        } catch (...) {
        }
    }
    if (parts.size() == 2) {
        int w = parts[0];
        int h = parts[1];
        int curX = windowQt->x();
        int curY = windowQt->y();
        int curW = windowQt->width();
        int curH = windowQt->height();
        int newX = curX + (curW - w) / 2;
        int newY = curY + (curH - h) / 2;
        windowQt->setGeometry(newX, newY, w, h);
    } else if (parts.size() >= 4) {
        int w = parts[0];
        int h = parts[1];
        int x = parts[2];
        int y = parts[3];
        windowQt->setGeometry(x, y, w, h);
    }
}

bool QtWindow::printDialog(int pageCount) {
    QPointer<QMainWindow> window = windowQt;
    // on the heap: a window that closes while it is up deletes it
    auto *dialog = new QPrintDialog(printer.get(), windowQt);
    if (pageCount > 0) {
        dialog->setMinMax(1, pageCount);
        dialog->setOption(QAbstractPrintDialog::PrintPageRange);
    }
    int result = dialog->exec();
    // the window closed while the dialog was up (this window is gone)
    if (!window) return false;
    delete dialog;
    if (result != QDialog::Accepted) {
        printer.reset();
        return false;
    }
    return true;
}

QString QtWindow::printJobName(const QString &title) {
    if (!title.isEmpty()) return title;
    return webEngineView->title().isEmpty() ? QStringLiteral("FullStacked")
                                            : webEngineView->title();
}

void QtWindow::print() {
    // one print at a time
    if (printer || !webEngineView) return;
    printer = std::make_unique<QPrinter>(QPrinter::HighResolution);
    printer->setDocName(printJobName(QString()));
    if (!printDialog(0)) return;
    // printFinished releases the printer
    webEngineView->print(printer.get());
}

void QtWindow::printDocument(const QString &html, const QString &title) {
    if (printer || printView || !webEngineView) return;
    printHtml = html.toUtf8();
    // never shown: printed as Qt WebEngine prints a page, at the paper's width
    printView = new QWebEngineView();
    printView->setAttribute(Qt::WA_DontShowOnScreen);
    auto *page = new QWebEnginePage(QWebEngineProfile::defaultProfile(), printView);
    page->settings()->setAttribute(QWebEngineSettings::JavascriptEnabled, false);
    printView->setPage(page);
    auto done = [this]() {
        printer.reset();
        printHtml.clear();
        if (printView) printView->deleteLater();
        printView = nullptr;
    };
    QObject::connect(printView, &QWebEngineView::printFinished, windowQt, [done](bool) { done(); });
    QObject::connect(printView, &QWebEngineView::loadFinished, windowQt, [this, title, done](bool ok) {
        if (!printView || printer) return;
        if (!ok) return done();
        printer = std::make_unique<QPrinter>(QPrinter::HighResolution);
        printer->setDocName(printJobName(title));
        if (!printDialog(0)) return done();
        printView->print(printer.get());
    });
    printView->load(QUrl(QString("fs://ctx-%1%2").arg(ctx).arg(PRINT_DOCUMENT_PATH)));
}

void QtWindow::printPdf(const QByteArray &data, const QString &title) {
    if (printer || !webEngineView) return;
    QBuffer buffer;
    buffer.setData(data);
    buffer.open(QIODevice::ReadOnly);
    QPdfDocument document;
    document.load(&buffer);
    int pageCount = document.pageCount();
    if (document.status() != QPdfDocument::Status::Ready || pageCount == 0) return;

    // each page at its own size (points), no margins
    auto layoutOf = [&](int page) {
        QSizeF size = document.pagePointSize(page);
        bool landscape = size.width() > size.height();
        return QPageLayout(
            QPageSize(landscape ? size.transposed() : size, QPageSize::Point,
                      QString(), QPageSize::ExactMatch),
            landscape ? QPageLayout::Landscape : QPageLayout::Portrait,
            QMarginsF(0, 0, 0, 0));
    };
    printer = std::make_unique<QPrinter>(QPrinter::HighResolution);
    printer->setDocName(printJobName(title));
    printer->setFullPage(true);
    printer->setPageLayout(layoutOf(0));
    if (!printDialog(pageCount)) return;
    // the dialog's printer gives its own paper: back to the pages' sizes
    printer->setFullPage(true);

    int from = printer->fromPage() > 0 ? printer->fromPage() - 1 : 0;
    int to = printer->toPage() > 0 ? std::min(printer->toPage(), pageCount) - 1
                                    : pageCount - 1;
    // the pages are images: at most 300 dpi, enough for labels and slips
    int dpi = std::min(printer->resolution(), 300);
    qreal scale = printer->resolution() / 72.0;
    printer->setPageLayout(layoutOf(from));
    QPainter painter;
    if (painter.begin(printer.get())) {
        for (int page = from; page <= to; page++) {
            QSizeF points = document.pagePointSize(page);
            if (page > from) {
                // a page of another size than the one before gets its own paper
                if (points != document.pagePointSize(page - 1))
                    printer->setPageLayout(layoutOf(page));
                printer->newPage();
            }
            QImage image = document.render(
                page, QSize(qRound(points.width() * dpi / 72),
                            qRound(points.height() * dpi / 72)));
            // at the page's own size on the paper: no scaling
            painter.drawImage(QRectF(0, 0, points.width() * scale,
                                     points.height() * scale),
                              image);
        }
        painter.end();
    }
    printer.reset();
}

void QtWindow::close() {
    if (windowQt) {
        QMainWindow *win = windowQt;
        windowQt = nullptr;
        // first, so no stream data reaches this window anymore
        App::instance->close(ctx);
        // deleted with the page
        bridge = nullptr;
        webEngineView = nullptr;
        delete win;
    }
}