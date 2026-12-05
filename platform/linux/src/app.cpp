#include "./app.h"
#include "./core.h"
#include "./utils.h"
#include <iostream>

App::App() {
    App::instance = this;
}

App::~App() {
    delete gui;
}

void App::open(uint8_t ctx, const std::string &pinKey) {
    auto it = activeWindows.find(ctx);
    if (it != activeWindows.end()) {
        it->second->bringToFront(false);
        return;
    }

    if (Core::check(ctx) == 0) {
        Core::startWithCtx(rootDir, buildDir, ctx);
    }

    Window *window = gui->createWindow(ctx);
    {
        std::lock_guard<std::mutex> lock(activeWindowsMutex);
        activeWindows[ctx] = window;
    }
    PinInfo pin;
    if (!pinKey.empty() && Pins::read(rootDir, pinKey, pin)) {
        window->setPin(pin);
    }
    if (kiosk) {
        window->setFullscreen();
    }
}

// The window of ctx to the front; a running context without a window gets
// one, as on /open. Never another window for a context that isn't running.
int App::focus(uint8_t ctx) {
    auto it = activeWindows.find(ctx);
    if (it != activeWindows.end()) {
        it->second->bringToFront(false);
        return 200;
    }
    if (Core::check(ctx) == 0) {
        return 409;
    }
    open(ctx);
    return 200;
}

void App::close(uint8_t ctx) {
    bool found = false;
    {
        std::lock_guard<std::mutex> lock(activeWindowsMutex);
        auto it = activeWindows.find(ctx);
        if (it != activeWindows.end()) {
            activeWindows.erase(it);
            found = true;
        }
    }
    if (found) {
        Core::stop(ctx);
    }
}

void App::safeTrigger() {
    if (isSafeRunning) return;
    isSafeRunning = true;

    std::vector<uint8_t> ctxs;
    for (const auto &pair : activeWindows) {
        ctxs.push_back(pair.first);
    }
    for (uint8_t c : ctxs) {
        Window *w = nullptr;
        {
            std::lock_guard<std::mutex> lock(activeWindowsMutex);
            auto it = activeWindows.find(c);
            if (it != activeWindows.end()) {
                w = it->second;
                activeWindows.erase(it);
            }
        }
        if (w) {
            w->close();
            delete w;
        }
        Core::stop(c);
    }

    uint8_t safeCtx = Core::startSafe(rootDir, buildDir);
    open(safeCtx);

    isSafeRunning = false;
}

// A deeplink comes from the outside: the core gives it to one main context,
// the one whose deeplink plugin claims it (its page focuses what it shows).
// When no main context may take it (-1), or every one declined it (the open
// window callback), a main window starts, as at launch (the shell, or the
// project of initialDirectory), and gets the link. A window still opening
// (a cold start) takes it itself.
void App::deepLink(const std::string &url) {
    if (Core::openURL(url) == -1) {
        openMainWindow(url);
    }
}

void App::openMainWindow(const std::string &url) {
    uint8_t mainCtx = Core::start(rootDir, buildDir);
    open(mainCtx);
    Core::deepLink(mainCtx, url);
}

void App::onStreamData(uint8_t ctx, uint32_t streamId,
                       const std::vector<uint8_t> &data) {
    // held during the call so the window cannot be erased and deleted
    std::lock_guard<std::mutex> lock(activeWindowsMutex);
    auto it = activeWindows.find(ctx);
    if (it != activeWindows.end()) {
        it->second->onStreamData(streamId, data);
    }
}

int App::run(int argc, char *argv[]) {
    Core::init();
    Core::setStreamCallback([this](uint8_t ctx, uint32_t streamId,
                                   const std::vector<uint8_t> &data) {
        onStreamData(ctx, streamId, data);
    });
    Core::setOpenWindowCallback([this](const std::string &url) {
        gui->runOnMain([this, url]() { openMainWindow(url); });
    });

    const char *homeEnv = getenv("HOME");
    rootDir = (homeEnv ? std::string(homeEnv) : "/tmp") + "/FullStacked";
    buildDir = getAppDir();

    return gui->run(
        argc, argv,
        [this]() {
            uint8_t mainCtx = this->safe ? Core::startSafe(rootDir, buildDir)
                                         : Core::start(rootDir, buildDir);
            open(mainCtx);
            if (!this->deeplink.empty()) {
                deepLink(this->deeplink);
            }
        },
        [this](const std::string &url) { deepLink(url); });
}
