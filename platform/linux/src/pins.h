#ifndef PINS_H
#define PINS_H

#include <string>
#include <utility>

// A pinned project, as the core wrote it in
// <projects>/.git/fullstacked/pins/<key>/ (core/internal/pins)
struct PinInfo {
        std::string key;
        std::string project;
        std::string link;
        std::string name;
        // the pin's folder: icon-<size>.png, icon.ico, ...
        std::string dir;

        // the desktop entry, icon and window app id of the pin
        std::string appId() const {
            return "fullstacked-" + key;
        }
        std::string png(int size) const;
};

// The pins' launchers on Linux: a desktop entry per pin in
// ~/.local/share/applications (the app grid), its icons in the user's
// hicolor theme. The entry opens the pin's link (xdg-open, the fullstacked://
// handler), and the window of a project started from its pin takes the
// entry's app id, so the dock shows it apart with its own icon.
namespace Pins {
    // false when key names no pin: a page names a pin, never hands its link or
    // icons to the host
    bool read(const std::string &projectsRoot, const std::string &key,
              PinInfo &pin);
    // the key of the pin in a /pin or /unpin request's data (the Pin JSON)
    std::string keyOf(const std::string &data);
    // GET /pin, GET /unpin: status and message
    std::pair<int, std::string> pin(const std::string &projectsRoot,
                                    const std::string &key);
    std::pair<int, std::string> unpin(const std::string &key);
    // a query parameter of a URI, percent-decoded ("" when missing)
    std::string queryParam(const std::string &uri, const std::string &name);
    // a string field of a JSON object (the first one by that name)
    bool jsonString(const std::string &json, const std::string &field,
                    std::string &value);
} // namespace Pins

#endif
