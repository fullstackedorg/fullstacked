#ifndef WebkitGTKGUI_H_
#define WebkitGTKGUI_H_

#include "../gui.h"
#include <gtkmm/application.h>
#include <gtkmm/window.h>
#include <map>
#include <string>
#include <vector>
#include <webkit/webkit.h>

class GtkBridge;

class WebkitGTKWindow : public Window {
        friend class WebkitGTKGUI;

    private:
        Gtk::Window *windowGTK = nullptr;
        WebKitWebView *webview = nullptr;
        Glib::RefPtr<Gtk::Application> app;

        Gtk::Window *authWindowGTK = nullptr;
        bool authResolved = false;

        // calls, stream frames and requests of the page (bridge.cpp)
        GtkBridge *bridge = nullptr;

        static void onAuthMessage(WebKitUserContentManager *manager,
                                  JSCValue *value, gpointer userData);
        // a print of the page (print.js): null for the page,
        // { pdf: base64, title } or { html, title } for a frame's document
        static void onPrintMessage(WebKitUserContentManager *manager,
                                   JSCValue *value, gpointer userData);
        // WebKit's own print (a frame's: the PDF viewer's), never its dialog
        static gboolean onWebKitPrint(WebKitWebView *view,
                                      WebKitPrintOperation *operation,
                                      gpointer userData);
        void printPdf(const std::string &data, const std::string &title);
        void printDocument(const std::string &html, const std::string &title);
        // the print dialog of WebKit's print operation, on the page or on
        // a frame's document loaded on its own
        void printView(WebKitWebView *view, const std::string &title,
                       bool ownView);
        std::string printJobName(const std::string &title);
        static void onCloseMessage(WebKitUserContentManager *manager,
                                   JSCValue *value, gpointer userData);
        static gboolean navigationDecidePolicy(
            WebKitWebView *view, WebKitPolicyDecision *decision,
            WebKitPolicyDecisionType decision_type, gpointer user_data);
        static GtkWidget *
        onCreateWebView(WebKitWebView *view,
                        WebKitNavigationAction *navigation_action,
                        gpointer user_data);
        static gboolean authNavigationDecidePolicy(
            WebKitWebView *view, WebKitPolicyDecision *decision,
            WebKitPolicyDecisionType decision_type, gpointer user_data);
        static void onAuthLoadChanged(WebKitWebView *view,
                                      WebKitLoadEvent load_event,
                                      gpointer user_data);
        static gboolean onAuthLoadFailed(WebKitWebView *view,
                                         WebKitLoadEvent load_event,
                                         const char *failing_uri, GError *error,
                                         gpointer user_data);
        static void onAuthWebViewClose(WebKitWebView *view, gpointer user_data);

        void initWindow();
        void handleSchemeRequest(WebKitURISchemeRequest *request);

        GtkWidget *createAuthWebView(WebKitNavigationAction *navigation_action);
        void closeAuthWindow(bool canceled = false);
        bool checkAuthUri(const std::string &uri);

    public:
        static void
        webKitURISchemeRequestCallback(WebKitURISchemeRequest *request,
                                       gpointer userData);

        WebkitGTKWindow(uint8_t ctx, Glib::RefPtr<Gtk::Application> app);
        ~WebkitGTKWindow() override;

        void onStreamData(uint32_t streamId,
                          const std::vector<uint8_t> &data) override;
        void bringToFront(bool reload) override;
        void setFullscreen() override;
        void setTitle(const std::string &title) override;
        void setPin(const PinInfo &pin) override;
        void evaluateJavaScript(const std::string &script) override;
        std::string getSize() override;
        void resize(const std::string &size) override;
        void close() override;
};

class WebkitGTKGUI : public GUI {
    public:
        int run(int &argc, char **argv, std::function<void()> onReady,
                std::function<void(const std::string &)> onDeepLink) override;
        Window *createWindow(uint8_t ctx) override;
        void runOnMain(std::function<void()> task) override;

    private:
        Glib::RefPtr<Gtk::Application> app;
};

#endif