#include "./gtk.h"
#include "./bridge.h"
#include "../app.h"
#include "../core.h"
#include "../utils.h"
#include "../../bin/print_js.h"
#include <gio/gio.h>
#include <glib/gstdio.h>
#include <gtk/gtkunixprint.h>
#include <unistd.h>
#include <gobject/gsignal.h>
#include <gtk/gtkwidget.h>
#include <gtkmm/eventcontrollerkey.h>
#include <gdk/gdkkeysyms.h>
#ifdef GDK_WINDOWING_WAYLAND
#include <gdk/wayland/gdkwayland.h>
#endif
#include <iostream>
#include <sstream>

Window *WebkitGTKGUI::createWindow(uint8_t ctx) {
    return new WebkitGTKWindow(ctx, app);
}

void WebkitGTKGUI::runOnMain(std::function<void()> task) {
    g_idle_add_full(
        G_PRIORITY_DEFAULT,
        [](gpointer data) -> gboolean {
            auto *task = static_cast<std::function<void()> *>(data);
            (*task)();
            delete task;
            return G_SOURCE_REMOVE;
        },
        new std::function<void()>(std::move(task)), nullptr);
}

int WebkitGTKGUI::run(int &argc, char **argv, std::function<void()> onReady,
                      std::function<void(const std::string &)> onDeepLink) {
    // org.fullstacked is single instance: a second launch forwards its command
    // line here (fullstacked:// deeplinks) and exits. Unknown options such as
    // --kiosk are passed through since the app handles its command line.
    app = Gtk::Application::create(
        "org.fullstacked", Gio::Application::Flags::HANDLES_COMMAND_LINE);
    // hicolor theme icon installed with org.fullstacked.desktop (utils.cpp)
    Gtk::Window::set_default_icon_name("org.fullstacked");
    // the page posts its calls to /call and /sync (see bridge.cpp)
    Core::setPlatform("linux", true);
    WebKitWebContext *context = webkit_web_context_get_default();
    webkit_web_context_register_uri_scheme(
        context, "fs", WebkitGTKWindow::webKitURISchemeRequestCallback, nullptr,
        nullptr);
    app->signal_startup().connect(onReady);
    app->signal_command_line().connect(
        [onDeepLink](
            const Glib::RefPtr<Gio::ApplicationCommandLine> &cmdline) -> int {
            // The first launch reads its own arguments in main.cpp
            if (!cmdline->is_remote()) {
                return 0;
            }
            int cmdArgc = 0;
            char **cmdArgv = cmdline->get_arguments(cmdArgc);
            for (int i = 1; i < cmdArgc; i++) {
                std::string arg(cmdArgv[i]);
                if (arg.rfind("fullstacked", 0) == 0) {
                    onDeepLink(arg);
                }
            }
            g_strfreev(cmdArgv);
            return 0;
        },
        false);
    return app->run(argc, argv);
}

WebkitGTKWindow::WebkitGTKWindow(uint8_t pCtx,
                                 Glib::RefPtr<Gtk::Application> pApp) {
    ctx = pCtx;
    app = pApp;
    initWindow();
}

WebkitGTKWindow::~WebkitGTKWindow() {
    close();
}

void WebkitGTKWindow::webKitURISchemeRequestCallback(
    WebKitURISchemeRequest *request, gpointer userData) {
    WebKitWebView *wv = webkit_uri_scheme_request_get_web_view(request);
    WebkitGTKWindow *win = nullptr;
    if (wv) {
        win = static_cast<WebkitGTKWindow *>(
            g_object_get_data(G_OBJECT(wv), "fullstacked_window"));
    }
    if (!win && App::instance && !App::instance->activeWindows.empty()) {
        win = static_cast<WebkitGTKWindow *>(
            App::instance->activeWindows.begin()->second);
    }
    if (win) {
        win->handleSchemeRequest(request);
    }
}

void WebkitGTKWindow::onAuthMessage(WebKitUserContentManager *manager,
                                    JSCValue *value, gpointer userData) {
    auto *win = static_cast<WebkitGTKWindow *>(userData);
    char *valStr = jsc_value_to_string(value);
    std::string payload(valStr ? valStr : "");
    g_free(valStr);

    if (!payload.empty()) {
        std::string script =
            "window.postMessage(Object.fromEntries(new URLSearchParams(" +
            jsString(payload) + ")), \"*\");";
        win->evaluateJavaScript(script);
        win->authResolved = true;
        win->closeAuthWindow(false);
    }
}

// a print is up (one print at a time, for every window)
static bool printing = false;

void WebkitGTKWindow::onPrintMessage(WebKitUserContentManager *manager,
                                     JSCValue *value, gpointer userData) {
    auto *win = static_cast<WebkitGTKWindow *>(userData);
    if (!jsc_value_is_object(value)) {
        if (win->webview) win->printView(win->webview, "", false);
        return;
    }
    auto property = [value](const char *name) {
        JSCValue *property = jsc_value_object_get_property(value, name);
        char *text = jsc_value_to_string(property);
        std::string result(text ? text : "");
        g_free(text);
        g_object_unref(property);
        return result;
    };
    if (jsc_value_object_has_property(value, "html")) {
        win->printDocument(property("html"), property("title"));
        return;
    }
    gsize size = 0;
    guchar *pdf = g_base64_decode(property("pdf").c_str(), &size);
    std::string data(reinterpret_cast<char *>(pdf), size);
    g_free(pdf);
    win->printPdf(data, property("title"));
}

// WebKit prints on its own only for what print.js cannot reach: a frame of
// another origin, which WebKit's PDF viewer is. Its dialog would print the
// whole page: print.js prints the PDF of the frame in use instead
gboolean WebkitGTKWindow::onWebKitPrint(WebKitWebView *view,
                                       WebKitPrintOperation *operation,
                                       gpointer userData) {
    webkit_web_view_evaluate_javascript(
        view, "window[Symbol.for('fullstacked.print')]?.viewerPrinted()", -1,
        nullptr, nullptr, nullptr, nullptr, nullptr);
    return TRUE;
}

// a PDF print in progress: its PDF, in a file for the print job
struct PdfPrint {
    std::string path;
    std::string jobName;
};

std::string WebkitGTKWindow::printJobName(const std::string &title) {
    if (!title.empty()) return title;
    const char *pageTitle = webview ? webkit_web_view_get_title(webview) : nullptr;
    return pageTitle && *pageTitle ? pageTitle : "FullStacked";
}

// a print of WebKit's: the page, or a frame's document in a view of its own
// (ownView: released once printed)
void WebkitGTKWindow::printView(WebKitWebView *view, const std::string &title,
                                bool ownView) {
    if (printing && !ownView) return;
    if (!windowGTK) {
        printing = false;
        if (ownView) g_object_unref(view);
        return;
    }
    printing = true;
    WebKitPrintOperation *operation = webkit_print_operation_new(view);
    GtkPrintSettings *settings = gtk_print_settings_new();
    gtk_print_settings_set(settings, GTK_PRINT_SETTINGS_OUTPUT_BASENAME,
                           printJobName(title).c_str());
    webkit_print_operation_set_print_settings(operation, settings);
    g_object_unref(settings);
    auto release = +[](WebKitPrintOperation *operation, gpointer data) {
        printing = false;
        if (data) g_object_unref(data);
        g_object_unref(operation);
    };
    gpointer owned = ownView ? view : nullptr;
    g_signal_connect(operation, "finished", G_CALLBACK(release), owned);
    // returns once the dialog closes; a print sent goes on to "finished"
    if (webkit_print_operation_run_dialog(operation, GTK_WINDOW(windowGTK->gobj())) ==
        WEBKIT_PRINT_OPERATION_RESPONSE_CANCEL) {
        g_signal_handlers_disconnect_by_func(operation, (gpointer)release, owned);
        release(operation, owned);
    }
}

// a frame's document: loaded on its own in a view never shown, whose
// requests go to this window's (handleSchemeRequest), printed once loaded
struct DocumentPrint {
    WebkitGTKWindow *window;
    std::string title;
};

void WebkitGTKWindow::printDocument(const std::string &html,
                                   const std::string &title) {
    if (printing || !webview) return;
    printing = true;
    auto *view = WEBKIT_WEB_VIEW(g_object_ref_sink(webkit_web_view_new()));
    g_object_set_data(G_OBJECT(view), "fullstacked_window", this);
    g_signal_connect_data(
        view, "load-changed",
        G_CALLBACK(+[](WebKitWebView *view, WebKitLoadEvent event, gpointer data) {
            if (event != WEBKIT_LOAD_FINISHED) return;
            auto print = *static_cast<DocumentPrint *>(data);
            g_signal_handlers_disconnect_by_data(view, data);
            print.window->printView(view, print.title, true);
        }),
        new DocumentPrint{this, title},
        +[](gpointer data, GClosure *) { delete static_cast<DocumentPrint *>(data); },
        GConnectFlags(0));
    webkit_web_view_load_html(view, html.c_str(), "fs://localhost/");
}

void WebkitGTKWindow::printPdf(const std::string &data,
                               const std::string &title) {
    if (printing || !windowGTK || data.empty()) return;
    // the printer reads the PDF as it is: every page at its own size
    gchar *path = nullptr;
    int fd = g_file_open_tmp("fullstacked-print-XXXXXX.pdf", &path, nullptr);
    if (fd < 0) return;
    bool written = ::write(fd, data.data(), data.size()) == (ssize_t)data.size();
    ::close(fd);
    auto *print = new PdfPrint{path, title};
    g_free(path);
    if (!written) {
        g_unlink(print->path.c_str());
        delete print;
        return;
    }
    print->jobName = printJobName(title);

    printing = true;
    GtkWidget *dialog = gtk_print_unix_dialog_new(
        nullptr, GTK_WINDOW(windowGTK->gobj()));
    GtkPrintSettings *settings = gtk_print_settings_new();
    gtk_print_settings_set(settings, GTK_PRINT_SETTINGS_OUTPUT_BASENAME,
                           print->jobName.c_str());
    gtk_print_settings_set(settings, GTK_PRINT_SETTINGS_OUTPUT_FILE_FORMAT,
                           "pdf");
    gtk_print_unix_dialog_set_settings(GTK_PRINT_UNIX_DIALOG(dialog), settings);
    g_object_unref(settings);
    gtk_window_set_modal(GTK_WINDOW(dialog), true);
    g_signal_connect(
        dialog, "response",
        G_CALLBACK(+[](GtkDialog *dialog, int response, gpointer data) {
            auto *print = static_cast<PdfPrint *>(data);
            auto *unixDialog = GTK_PRINT_UNIX_DIALOG(dialog);
            GtkPrinter *printer =
                gtk_print_unix_dialog_get_selected_printer(unixDialog);
            if (response == GTK_RESPONSE_OK && printer &&
                gtk_printer_accepts_pdf(printer)) {
                GtkPrintSettings *settings =
                    gtk_print_unix_dialog_get_settings(unixDialog);
                GtkPrintJob *job = gtk_print_job_new(
                    print->jobName.c_str(), printer, settings,
                    gtk_print_unix_dialog_get_page_setup(unixDialog));
                g_object_unref(settings);
                if (gtk_print_job_set_source_file(job, print->path.c_str(),
                                                  nullptr)) {
                    // the file goes once the job is sent
                    gtk_print_job_send(
                        job,
                        +[](GtkPrintJob *, gpointer data, const GError *) {},
                        print, +[](gpointer data) {
                            auto *print = static_cast<PdfPrint *>(data);
                            g_unlink(print->path.c_str());
                            delete print;
                        });
                    g_object_unref(job);
                    print = nullptr;
                } else {
                    g_object_unref(job);
                }
            }
            if (print) {
                g_unlink(print->path.c_str());
                delete print;
            }
            printing = false;
            gtk_window_destroy(GTK_WINDOW(dialog));
        }),
        print);
    gtk_window_present(GTK_WINDOW(dialog));
}

void WebkitGTKWindow::onCloseMessage(WebKitUserContentManager *manager,
                                     JSCValue *value, gpointer userData) {
    auto *win = static_cast<WebkitGTKWindow *>(userData);
    win->closeAuthWindow(true);
}

void WebkitGTKWindow::onAuthWebViewClose(WebKitWebView *view,
                                         gpointer user_data) {
    auto *win = static_cast<WebkitGTKWindow *>(user_data);
    win->closeAuthWindow(true);
}

gboolean WebkitGTKWindow::navigationDecidePolicy(
    WebKitWebView *view, WebKitPolicyDecision *decision,
    WebKitPolicyDecisionType decision_type, gpointer user_data) {
    if (decision_type == WEBKIT_POLICY_DECISION_TYPE_NAVIGATION_ACTION ||
        decision_type == WEBKIT_POLICY_DECISION_TYPE_NEW_WINDOW_ACTION) {
        auto *navigation = WEBKIT_NAVIGATION_POLICY_DECISION(decision);
        WebKitNavigationAction *action =
            webkit_navigation_policy_decision_get_navigation_action(navigation);
        WebKitURIRequest *req = webkit_navigation_action_get_request(action);
        const char *uri = webkit_uri_request_get_uri(req);

        if (uri) {
            std::string uriStr(uri);
            if (uriStr.find("localhost") == std::string::npos &&
                uriStr.find("fs://") != 0 && uriStr.find("data:") != 0 &&
                uriStr.find("about:") != 0 && uriStr.find("blob:") != 0) {
                std::string cmd = "xdg-open '" + uriStr + "' 2>/dev/null &";
                system(cmd.c_str());
                webkit_policy_decision_ignore(decision);
                return true;
            }
        }
    }
    return false;
}

GtkWidget *
WebkitGTKWindow::onCreateWebView(WebKitWebView *view,
                                 WebKitNavigationAction *navigation_action,
                                 gpointer user_data) {
    auto *win = static_cast<WebkitGTKWindow *>(user_data);
    return win->createAuthWebView(navigation_action);
}

GtkWidget *
WebkitGTKWindow::createAuthWebView(WebKitNavigationAction *navigation_action) {
    WebKitURIRequest *req =
        navigation_action
            ? webkit_navigation_action_get_request(navigation_action)
            : nullptr;
    const char *uri = req ? webkit_uri_request_get_uri(req) : nullptr;
    std::string uriStr = uri ? uri : "";

    if (!uriStr.empty() && uriStr.find("auth") == std::string::npos &&
        uriStr.find("localhost") == std::string::npos &&
        uriStr.find("fs://") != 0) {
        std::string cmd = "xdg-open '" + uriStr + "' 2>/dev/null &";
        system(cmd.c_str());
        return nullptr;
    }

    if (authWindowGTK) {
        authResolved = true;
        Gtk::Window *oldWin = authWindowGTK;
        authWindowGTK = nullptr;
        delete oldWin;
    }

    authResolved = false;
    authWindowGTK = new Gtk::Window();
    authWindowGTK->set_title("Authentication");
    authWindowGTK->set_default_size(500, 600);

    GtkWidget *authWebviewWidget = GTK_WIDGET(
        g_object_new(WEBKIT_TYPE_WEB_VIEW, "related-view", webview, NULL));
    WebKitWebView *authWebview = WEBKIT_WEB_VIEW(authWebviewWidget);

    WebKitWindowProperties *props =
        webkit_web_view_get_window_properties(authWebview);
    if (props) {
        GdkRectangle geometry;
        webkit_window_properties_get_geometry(props, &geometry);
        if (geometry.width > 0 && geometry.height > 0) {
            authWindowGTK->set_default_size(geometry.width, geometry.height);
        }
    }

    WebKitSettings *settings = webkit_web_view_get_settings(authWebview);
    webkit_settings_set_enable_developer_extras(settings, true);
    webkit_settings_set_javascript_can_open_windows_automatically(settings,
                                                                  true);
    webkit_settings_set_enable_webgl(settings, true);

    WebKitUserContentManager *ucm =
        webkit_web_view_get_user_content_manager(authWebview);
    webkit_user_content_manager_register_script_message_handler(ucm, "auth",
                                                                NULL);
    webkit_user_content_manager_register_script_message_handler(ucm, "close",
                                                                NULL);
    g_signal_connect(ucm, "script-message-received::auth",
                     G_CALLBACK(WebkitGTKWindow::onAuthMessage), this);
    g_signal_connect(ucm, "script-message-received::close",
                     G_CALLBACK(WebkitGTKWindow::onCloseMessage), this);

    WebKitUserScript *userScript = webkit_user_script_new(
        "window.opener = {\n"
        "    postMessage: function(data) {\n"
        "        var q = (data && typeof data === 'object') ? new "
        "URLSearchParams(data).toString() : String(data);\n"
        "        if (window.webkit && window.webkit.messageHandlers && "
        "window.webkit.messageHandlers.auth) {\n"
        "            window.webkit.messageHandlers.auth.postMessage(q);\n"
        "        } else {\n"
        "            location.href = 'fullstacked-auth://auth?' + q;\n"
        "        }\n"
        "    }\n"
        "};\n"
        "var origClose = window.close;\n"
        "window.close = function() {\n"
        "    if (window.webkit && window.webkit.messageHandlers && "
        "window.webkit.messageHandlers.close) {\n"
        "        window.webkit.messageHandlers.close.postMessage('');\n"
        "    } else if (origClose) {\n"
        "        origClose.apply(window, arguments);\n"
        "    }\n"
        "};\n",
        WEBKIT_USER_CONTENT_INJECT_ALL_FRAMES,
        WEBKIT_USER_SCRIPT_INJECT_AT_DOCUMENT_START, nullptr, nullptr);
    webkit_user_content_manager_add_script(ucm, userScript);
    webkit_user_script_unref(userScript);

    g_signal_connect(authWebviewWidget, "decide-policy",
                     G_CALLBACK(WebkitGTKWindow::authNavigationDecidePolicy),
                     this);
    g_signal_connect(authWebviewWidget, "load-changed",
                     G_CALLBACK(WebkitGTKWindow::onAuthLoadChanged), this);
    g_signal_connect(authWebviewWidget, "load-failed",
                     G_CALLBACK(WebkitGTKWindow::onAuthLoadFailed), this);
    g_signal_connect(authWebviewWidget, "close",
                     G_CALLBACK(WebkitGTKWindow::onAuthWebViewClose), this);

    Gtk::Widget *widget = Glib::wrap(authWebviewWidget, false);
    authWindowGTK->set_child(*widget);
    app->add_window(*authWindowGTK);

    authWindowGTK->signal_close_request().connect(
        [this]() -> bool {
            closeAuthWindow(true);
            return false;
        },
        false);

    authWindowGTK->show();
    return authWebviewWidget;
}

bool WebkitGTKWindow::checkAuthUri(const std::string &u) {
    // Auth results: fullstacked-auth://auth?... fullstacked:// links are
    // deeplinks, not auth results.
    if (u.rfind("fullstacked-auth://", 0) == 0 ||
        u.rfind("fullstacked-ctx://", 0) == 0) {
        size_t qPos = u.find('?');
        std::string query =
            (qPos != std::string::npos) ? u.substr(qPos + 1) : "";
        std::string script =
            "window.postMessage(Object.fromEntries(new URLSearchParams(" +
            jsString(query) + ")), \"*\");";
        evaluateJavaScript(script);
        authResolved = true;
        closeAuthWindow(false);
        return true;
    }
    if ((u.find("localhost") != std::string::npos ||
         u.find("127.0.0.1") != std::string::npos) &&
        (u.find("code=") != std::string::npos ||
         u.find("token=") != std::string::npos ||
         u.find("access_token=") != std::string::npos)) {
        size_t qPos = u.find('?');
        std::string query =
            (qPos != std::string::npos) ? u.substr(qPos + 1) : "";
        std::string script =
            "window.postMessage(Object.fromEntries(new URLSearchParams(" +
            jsString(query) + ")), \"*\");";
        evaluateJavaScript(script);
        authResolved = true;
        closeAuthWindow(false);
        return true;
    }
    return false;
}

gboolean WebkitGTKWindow::authNavigationDecidePolicy(
    WebKitWebView *view, WebKitPolicyDecision *decision,
    WebKitPolicyDecisionType decision_type, gpointer user_data) {
    auto *win = static_cast<WebkitGTKWindow *>(user_data);
    if (decision_type == WEBKIT_POLICY_DECISION_TYPE_NAVIGATION_ACTION ||
        decision_type == WEBKIT_POLICY_DECISION_TYPE_NEW_WINDOW_ACTION) {
        auto *navigation = WEBKIT_NAVIGATION_POLICY_DECISION(decision);
        WebKitNavigationAction *action =
            webkit_navigation_policy_decision_get_navigation_action(navigation);
        WebKitURIRequest *req = webkit_navigation_action_get_request(action);
        const char *uri = req ? webkit_uri_request_get_uri(req) : nullptr;
        if (uri) {
            std::string u(uri);
            if (win->checkAuthUri(u)) {
                webkit_policy_decision_ignore(decision);
                return true;
            }
        }
    }
    return false;
}

void WebkitGTKWindow::onAuthLoadChanged(WebKitWebView *view,
                                        WebKitLoadEvent load_event,
                                        gpointer user_data) {
    auto *win = static_cast<WebkitGTKWindow *>(user_data);
    const char *uri = webkit_web_view_get_uri(view);
    if (uri) {
        win->checkAuthUri(std::string(uri));
    }
}

gboolean WebkitGTKWindow::onAuthLoadFailed(WebKitWebView *view,
                                           WebKitLoadEvent load_event,
                                           const char *failing_uri,
                                           GError *error, gpointer user_data) {
    auto *win = static_cast<WebkitGTKWindow *>(user_data);
    if (failing_uri && win->checkAuthUri(std::string(failing_uri))) {
        return TRUE;
    }
    return FALSE;
}

void WebkitGTKWindow::closeAuthWindow(bool canceled) {
    if (authWindowGTK) {
        if (canceled && !authResolved) {
            authResolved = true;
            evaluateJavaScript("window.postMessage(new Error(`Authentication "
                               "Canceled`), \"*\");");
        }
        Gtk::Window *win = authWindowGTK;
        authWindowGTK = nullptr;
        delete win;
    }
}

// The system's light or dark setting (GNOME's, which the other desktops and
// the settings portal follow); light when there is none
static bool systemPrefersDark() {
    GSettingsSchemaSource *source = g_settings_schema_source_get_default();
    if (!source) {
        return false;
    }
    GSettingsSchema *schema = g_settings_schema_source_lookup(
        source, "org.gnome.desktop.interface", TRUE);
    if (!schema) {
        return false;
    }
    bool hasKey = g_settings_schema_has_key(schema, "color-scheme");
    g_settings_schema_unref(schema);
    if (!hasKey) {
        return false;
    }
    GSettings *settings = g_settings_new("org.gnome.desktop.interface");
    gchar *scheme = g_settings_get_string(settings, "color-scheme");
    bool dark = g_strcmp0(scheme, "prefer-dark") == 0;
    g_free(scheme);
    g_object_unref(settings);
    return dark;
}

void WebkitGTKWindow::initWindow() {
    // Until the page paints, the window and the webview show the system's
    // background (light or dark), never a white page: the core holds the
    // page's scripts until its first frame
    // (core/internal/router/first-paint.go)
    bool dark = systemPrefersDark();
    g_object_set(gtk_settings_get_default(),
                 "gtk-application-prefer-dark-theme", dark, nullptr);

    windowGTK = new Gtk::Window();
    windowGTK->set_title("FullStacked");
    windowGTK->set_default_size(800, 600);
    windowGTK->signal_close_request().connect(
        [this]() -> bool {
            close();
            return false;
        },
        false);
    // added before it is shown: the window takes the org.fullstacked app id
    // when realized, the shell matches it to org.fullstacked.desktop
    app->add_window(*windowGTK);
    // links claimed alike go to the window focused last
    windowGTK->property_is_active().signal_changed().connect([this]() {
        if (windowGTK && windowGTK->is_active()) {
            Core::focused(ctx);
        }
    });
    windowGTK->show();

    GtkWidget *webviewWidget = webkit_web_view_new();
    webview = WEBKIT_WEB_VIEW(webviewWidget);
    g_object_set_data(G_OBJECT(webview), "fullstacked_window", this);
    GdkRGBA background = dark ? GdkRGBA{0, 0, 0, 1} : GdkRGBA{1, 1, 1, 1};
    webkit_web_view_set_background_color(webview, &background);

    Gtk::Widget *widget = Glib::wrap(webviewWidget, false);
    windowGTK->set_child(*widget);

    WebKitSettings *settings = webkit_web_view_get_settings(webview);
    webkit_settings_set_enable_developer_extras(settings, true);
    webkit_settings_set_javascript_can_open_windows_automatically(settings,
                                                                  true);
    webkit_settings_set_enable_webgl(settings, true);

    bridge = new GtkBridge(ctx, webview);

    WebKitUserContentManager *ucm =
        webkit_web_view_get_user_content_manager(webview);

    // the browser's ways to print (docs/printing.md), in every frame: the
    // page, a PDF and a frame's document come here
    webkit_user_content_manager_register_script_message_handler(ucm, "print",
                                                                NULL);
    g_signal_connect(ucm, "script-message-received::print",
                     G_CALLBACK(WebkitGTKWindow::onPrintMessage), this);
    std::string printSource = std::string("(") + s_print_js + R"JS()({
    page: () => window.webkit.messageHandlers.print.postMessage(null),
    pdf: (pdf, title) => window.webkit.messageHandlers.print.postMessage({ pdf, title }),
    document: (html, title) => window.webkit.messageHandlers.print.postMessage({ html, title }),
});
)JS";
    WebKitUserScript *printScript = webkit_user_script_new(
        printSource.c_str(), WEBKIT_USER_CONTENT_INJECT_ALL_FRAMES,
        WEBKIT_USER_SCRIPT_INJECT_AT_DOCUMENT_START, nullptr, nullptr);
    webkit_user_content_manager_add_script(ucm, printScript);
    webkit_user_script_unref(printScript);

    g_signal_connect(webviewWidget, "print",
                     G_CALLBACK(WebkitGTKWindow::onWebKitPrint), this);
    g_signal_connect(webviewWidget, "decide-policy",
                     G_CALLBACK(WebkitGTKWindow::navigationDecidePolicy), this);
    g_signal_connect(webviewWidget, "create",
                     G_CALLBACK(WebkitGTKWindow::onCreateWebView), this);

    auto keyController = Gtk::EventControllerKey::create();
    keyController->set_propagation_phase(Gtk::PropagationPhase::CAPTURE);
    keyController->signal_key_pressed().connect(
        [](guint keyval, guint keycode, Gdk::ModifierType state) -> bool {
            bool isT = (keyval == GDK_KEY_t || keyval == GDK_KEY_T);
            bool isShift = (state & Gdk::ModifierType::SHIFT_MASK) !=
                           Gdk::ModifierType::NO_MODIFIER_MASK;
            bool isCtrlOrSuper = (state & (Gdk::ModifierType::CONTROL_MASK |
                                           Gdk::ModifierType::SUPER_MASK |
                                           Gdk::ModifierType::META_MASK)) !=
                                 Gdk::ModifierType::NO_MODIFIER_MASK;
            if (isT && isShift && isCtrlOrSuper) {
                if (App::instance) {
                    App::instance->safeTrigger();
                }
                return true;
            }
            return false;
        },
        false);
    windowGTK->add_controller(keyController);

    webkit_web_view_load_uri(webview, "fs://localhost");
}

void WebkitGTKWindow::handleSchemeRequest(WebKitURISchemeRequest *request) {
    const char *pathC = webkit_uri_scheme_request_get_path(request);
    std::string path = pathC ? pathC : "";
    if (path.empty()) {
        path = "/";
    }

    if (path == "/exit") {
        close();
        GtkBridge::respond(request, 200, "text/plain", "", 0);
        return;
    }

    if (path.rfind("/resize", 0) == 0) {
        const char *uriC = webkit_uri_scheme_request_get_uri(request);
        std::string uriStr = uriC ? uriC : "";
        size_t queryPos = uriStr.find("size=");
        if (queryPos != std::string::npos) {
            std::string sizeVal = uriStr.substr(queryPos + 5);
            size_t ampPos = sizeVal.find('&');
            if (ampPos != std::string::npos) {
                sizeVal = sizeVal.substr(0, ampPos);
            }
            g_idle_add(
                [](gpointer data) -> gboolean {
                    auto *payload = static_cast<
                        std::pair<WebkitGTKWindow *, std::string> *>(data);
                    payload->first->resize(payload->second);
                    delete payload;
                    return G_SOURCE_REMOVE;
                },
                new std::pair<WebkitGTKWindow *, std::string>(this, sizeVal));
            GtkBridge::respond(request, 200, "text/plain", "", 0);
        } else {
            std::string sizeStr = getSize();
            GtkBridge::respond(request, 200, "text/plain", sizeStr.data(),
                               sizeStr.size());
        }
        return;
    }

    if (path.rfind("/open", 0) == 0) {
        const char *uriC = webkit_uri_scheme_request_get_uri(request);
        std::string uriStr = uriC ? uriC : "";
        size_t queryPos = uriStr.find("ctx=");
        if (queryPos != std::string::npos) {
            uint8_t targetCtx =
                static_cast<uint8_t>(std::stoi(uriStr.substr(queryPos + 4)));
            App::instance->open(targetCtx, Pins::queryParam(uriStr, "pin"));
        }
        GtkBridge::respond(request, 200, "text/plain", "", 0);
        return;
    }

    if (path == "/focus" || path == "/pin" || path == "/unpin") {
        const char *uriC = webkit_uri_scheme_request_get_uri(request);
        std::string uriStr = uriC ? uriC : "";
        int status = 400;
        std::string message;
        if (path == "/focus") {
            std::string ctxParam = Pins::queryParam(uriStr, "ctx");
            int target = -1;
            try {
                target = std::stoi(ctxParam);
            } catch (...) {
            }
            if (target < 0 || target > 255) {
                message = "focus needs ?ctx=<id>";
            } else {
                status = App::instance->focus(static_cast<uint8_t>(target));
                if (status == 409) {
                    message = "context " + ctxParam + " is not running";
                }
            }
        } else {
            std::string key = Pins::keyOf(Pins::queryParam(uriStr, "data"));
            auto result = path == "/pin"
                              ? Pins::pin(App::instance->rootDir, key)
                              : Pins::unpin(key);
            status = result.first;
            message = result.second;
        }
        GtkBridge::respond(request, status, "text/plain", message.data(),
                           message.size());
        return;
    }

    if (bridge) {
        bridge->request(request, path);
    } else {
        GtkBridge::respond(request, 404, "text/plain", "Not Found", 9);
    }
}

// called from core threads, App holds the window while it runs
void WebkitGTKWindow::onStreamData(uint32_t streamId,
                                   const std::vector<uint8_t> &data) {
    if (bridge) bridge->onStreamData(streamId, data);
}

struct GtkEvalScriptPayload {
        WebKitWebView *webview;
        std::string script;
};

static gboolean dispatchEvalScriptGtk(gpointer userData) {
    auto *payload = static_cast<GtkEvalScriptPayload *>(userData);
    if (payload->webview && WEBKIT_IS_WEB_VIEW(payload->webview)) {
        webkit_web_view_evaluate_javascript(
            payload->webview, payload->script.c_str(),
            static_cast<gssize>(payload->script.size()), nullptr, nullptr,
            nullptr, nullptr, nullptr);
    }
    delete payload;
    return G_SOURCE_REMOVE;
}

void WebkitGTKWindow::evaluateJavaScript(const std::string &script) {
    if (!webview) return;
    auto *payload = new GtkEvalScriptPayload();
    payload->webview = webview;
    payload->script = script;
    g_idle_add(dispatchEvalScriptGtk, payload);
}

void WebkitGTKWindow::bringToFront(bool reload) {
    if (windowGTK) {
        windowGTK->show();
        windowGTK->present();
        if (reload && webview) {
            webkit_web_view_reload(webview);
        }
    } else {
        initWindow();
    }
}

void WebkitGTKWindow::setFullscreen() {
    if (windowGTK) {
        windowGTK->fullscreen();
    }
}

void WebkitGTKWindow::setTitle(const std::string &title) {
    if (windowGTK) {
        windowGTK->set_title(title);
    }
}

// The pin's name and icon, and on Wayland the pin's app id: the dock matches
// the window to the pin's desktop entry. X11 keeps the app's WM_CLASS (GTK 4
// sets it per application).
void WebkitGTKWindow::setPin(const PinInfo &pin) {
    if (!windowGTK) return;
    windowGTK->set_title(pin.name);
    windowGTK->set_icon_name(pin.appId());
#ifdef GDK_WINDOWING_WAYLAND
    std::string appId = pin.appId();
    auto apply = [this, appId]() {
        GdkSurface *surface =
            gtk_native_get_surface(GTK_NATIVE(windowGTK->gobj()));
        if (surface && GDK_IS_WAYLAND_TOPLEVEL(surface)) {
            gdk_wayland_toplevel_set_application_id(
                GDK_WAYLAND_TOPLEVEL(surface), appId.c_str());
        }
    };
    if (windowGTK->get_realized()) {
        apply();
    } else {
        windowGTK->signal_realize().connect(apply);
    }
#endif
}

std::string WebkitGTKWindow::getSize() {
    if (!windowGTK) return "800:600:0:0";
    if (windowGTK->is_fullscreen()) {
        return "kiosk";
    }
    if (windowGTK->is_maximized()) {
        return "fullscreen";
    }
    int w = windowGTK->get_width();
    int h = windowGTK->get_height();
    return std::to_string(w) + ":" + std::to_string(h) + ":0:0";
}

void WebkitGTKWindow::resize(const std::string &sizeVal) {
    if (!windowGTK) return;
    if (sizeVal == "kiosk") {
        windowGTK->fullscreen();
        return;
    }
    if (sizeVal == "fullscreen") {
        if (windowGTK->is_fullscreen()) {
            windowGTK->unfullscreen();
        }
        windowGTK->maximize();
        return;
    }
    if (windowGTK->is_fullscreen()) {
        windowGTK->unfullscreen();
    }
    if (windowGTK->is_maximized()) {
        windowGTK->unmaximize();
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
    if (parts.size() >= 2) {
        int w = parts[0];
        int h = parts[1];
        windowGTK->set_default_size(w, h);
    }
}

void WebkitGTKWindow::close() {
    closeAuthWindow(false);
    if (windowGTK) {
        Gtk::Window *win = windowGTK;
        windowGTK = nullptr;
        // first, so no stream data reaches this window anymore
        App::instance->close(ctx);
        delete bridge;
        bridge = nullptr;
        if (webview) {
            g_object_set_data(G_OBJECT(webview), "fullstacked_window", nullptr);
            webview = nullptr;
        }
        delete win;
    }
}
