#ifndef GUI_H_
#define GUI_H_

#include "./pins.h"
#include <cstdint>
#include <functional>
#include <string>
#include <vector>

class Window {
    public:
        uint8_t ctx = 0;
        virtual ~Window() = default;

        virtual void onStreamData(uint32_t streamId,
                                  const std::vector<uint8_t> &data) = 0;
        virtual void bringToFront(bool reload) = 0;
        virtual void setFullscreen() = 0;
        virtual void setTitle(const std::string &title) = 0;
        // the window of a project started from its pin: the pin's name,
        // icon and app id (its own dock entry, see pins.h)
        virtual void setPin(const PinInfo &pin) {
            setTitle(pin.name);
        }
        virtual void evaluateJavaScript(const std::string &script) = 0;
        virtual std::string getSize() = 0;
        virtual void resize(const std::string &size) = 0;
        virtual void close() = 0;
};

class GUI {
    public:
        virtual ~GUI() = default;

        // onDeepLink receives fullstacked:// links given to a second launch
        // of the app while it already runs.
        virtual int
        run(int &argc, char **argv, std::function<void()> onReady,
            std::function<void(const std::string &)> onDeepLink) = 0;
        virtual Window *createWindow(uint8_t ctx) = 0;
        // task on the UI thread, from any thread
        virtual void runOnMain(std::function<void()> task) = 0;
};

#endif