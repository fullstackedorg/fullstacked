#include "./pins.h"
#include <cstdlib>
#include <filesystem>
#include <fstream>
#include <regex>
#include <sstream>

namespace fs = std::filesystem;

static const int iconSizes[] = {16, 24, 32, 48, 64, 128, 256, 512};

std::string PinInfo::png(int size) const {
    return dir + "/icon-" + std::to_string(size) + ".png";
}

static bool validKey(const std::string &key) {
    static const std::regex pattern("^[a-z0-9-]+$");
    return !key.empty() && std::regex_match(key, pattern);
}

static std::string dataHome() {
    const char *xdg = getenv("XDG_DATA_HOME");
    if (xdg && *xdg) return xdg;
    const char *home = getenv("HOME");
    return std::string(home ? home : "/tmp") + "/.local/share";
}

static void appendUtf8(std::string &out, uint32_t cp) {
    if (cp < 0x80) {
        out += static_cast<char>(cp);
    } else if (cp < 0x800) {
        out += static_cast<char>(0xC0 | (cp >> 6));
        out += static_cast<char>(0x80 | (cp & 0x3F));
    } else if (cp < 0x10000) {
        out += static_cast<char>(0xE0 | (cp >> 12));
        out += static_cast<char>(0x80 | ((cp >> 6) & 0x3F));
        out += static_cast<char>(0x80 | (cp & 0x3F));
    } else {
        out += static_cast<char>(0xF0 | (cp >> 18));
        out += static_cast<char>(0x80 | ((cp >> 12) & 0x3F));
        out += static_cast<char>(0x80 | ((cp >> 6) & 0x3F));
        out += static_cast<char>(0x80 | (cp & 0x3F));
    }
}

static bool hex4(const std::string &s, size_t i, uint32_t &value) {
    if (i + 4 > s.size()) return false;
    value = 0;
    for (size_t j = i; j < i + 4; j++) {
        char c = s[j];
        value <<= 4;
        if (c >= '0' && c <= '9')
            value |= c - '0';
        else if (c >= 'a' && c <= 'f')
            value |= c - 'a' + 10;
        else if (c >= 'A' && c <= 'F')
            value |= c - 'A' + 10;
        else
            return false;
    }
    return true;
}

// pin.json is written by the core (encoding/json): flat string fields, the
// escapes of JSON (< for <, surrogate pairs)
bool Pins::jsonString(const std::string &json, const std::string &field,
                      std::string &value) {
    std::string needle = "\"" + field + "\"";
    size_t pos = json.find(needle);
    if (pos == std::string::npos) return false;
    pos = json.find(':', pos + needle.size());
    if (pos == std::string::npos) return false;
    pos = json.find_first_not_of(" \t\r\n", pos + 1);
    if (pos == std::string::npos || json[pos] != '"') return false;

    std::string out;
    for (size_t i = pos + 1; i < json.size(); i++) {
        char c = json[i];
        if (c == '"') {
            value = out;
            return true;
        }
        if (c != '\\') {
            out += c;
            continue;
        }
        if (++i >= json.size()) return false;
        switch (json[i]) {
        case '"':
            out += '"';
            break;
        case '\\':
            out += '\\';
            break;
        case '/':
            out += '/';
            break;
        case 'b':
            out += '\b';
            break;
        case 'f':
            out += '\f';
            break;
        case 'n':
            out += '\n';
            break;
        case 'r':
            out += '\r';
            break;
        case 't':
            out += '\t';
            break;
        case 'u': {
            uint32_t cp;
            if (!hex4(json, i + 1, cp)) return false;
            i += 4;
            uint32_t low;
            if (cp >= 0xD800 && cp <= 0xDBFF && i + 6 < json.size() &&
                json[i + 1] == '\\' && json[i + 2] == 'u' &&
                hex4(json, i + 3, low) && low >= 0xDC00 && low <= 0xDFFF) {
                cp = 0x10000 + ((cp - 0xD800) << 10) + (low - 0xDC00);
                i += 6;
            }
            appendUtf8(out, cp);
            break;
        }
        default:
            return false;
        }
    }
    return false;
}

bool Pins::read(const std::string &projectsRoot, const std::string &key,
                PinInfo &pin) {
    if (!validKey(key)) return false;
    std::string dir = projectsRoot + "/.git/fullstacked/pins/" + key;
    std::ifstream file(dir + "/pin.json");
    if (!file.is_open()) return false;
    std::stringstream buffer;
    buffer << file.rdbuf();
    std::string json = buffer.str();

    PinInfo read;
    if (!jsonString(json, "key", read.key) || read.key != key ||
        !jsonString(json, "project", read.project) ||
        !jsonString(json, "link", read.link) ||
        !jsonString(json, "name", read.name)) {
        return false;
    }
    read.dir = dir;
    pin = read;
    return true;
}

std::string Pins::queryParam(const std::string &uri, const std::string &name) {
    size_t q = uri.find('?');
    if (q == std::string::npos) return "";
    std::string query = uri.substr(q + 1);
    size_t hash = query.find('#');
    if (hash != std::string::npos) query = query.substr(0, hash);
    std::stringstream parts(query);
    std::string part;
    while (std::getline(parts, part, '&')) {
        size_t eq = part.find('=');
        if (part.substr(0, eq) != name) continue;
        std::string raw = eq == std::string::npos ? "" : part.substr(eq + 1);
        std::string out;
        for (size_t i = 0; i < raw.size(); i++) {
            uint32_t value;
            if (raw[i] == '%' && i + 2 < raw.size() &&
                hex4("00" + raw.substr(i + 1, 2), 0, value)) {
                // %XX: one byte (hex4 reads "00XX")
                out += static_cast<char>(value);
                i += 2;
            } else {
                out += raw[i];
            }
        }
        return out;
    }
    return "";
}

std::string Pins::keyOf(const std::string &data) {
    std::string key;
    jsonString(data, "key", key);
    return key;
}

// a value of type string in a desktop entry: \s \n \t \r \\ escapes
static std::string desktopString(const std::string &value) {
    std::string out;
    for (char c : value) {
        switch (c) {
        case '\\':
            out += "\\\\";
            break;
        case '\n':
            out += "\\n";
            break;
        case '\t':
            out += "\\t";
            break;
        case '\r':
            out += "\\r";
            break;
        default:
            out += c;
        }
    }
    return out;
}

// one quoted argument of Exec: " ` $ \ escaped inside the quotes, % doubled,
// then the whole as a desktop entry string (its backslashes doubled again)
static std::string execArgument(const std::string &arg) {
    std::string quoted = "\"";
    for (char c : arg) {
        if (c == '"' || c == '`' || c == '$' || c == '\\') {
            quoted += '\\';
            quoted += c;
        } else if (c == '%') {
            quoted += "%%";
        } else {
            quoted += c;
        }
    }
    quoted += '"';
    std::string out;
    for (char c : quoted) {
        if (c == '\\')
            out += "\\\\";
        else
            out += c;
    }
    return out;
}

std::pair<int, std::string> Pins::pin(const std::string &projectsRoot,
                                      const std::string &key) {
    PinInfo pin;
    if (!read(projectsRoot, key, pin)) return {400, "no pin " + key};

    std::error_code ec;
    std::string share = dataHome();

    // icons: the user's hicolor theme, where the dock and the app grid look
    for (int size : iconSizes) {
        std::string sizeDir = share + "/icons/hicolor/" + std::to_string(size) +
                              "x" + std::to_string(size) + "/apps";
        fs::create_directories(sizeDir, ec);
        fs::copy_file(pin.png(size), sizeDir + "/" + pin.appId() + ".png",
                      fs::copy_options::overwrite_existing, ec);
    }
    // a new mtime tells icon theme caches to look again
    fs::last_write_time(share + "/icons/hicolor",
                        fs::file_time_type::clock::now(), ec);

    std::string appsDir = share + "/applications";
    fs::create_directories(appsDir, ec);
    std::string entry = "[Desktop Entry]\n"
                        "Type=Application\n"
                        "Name=" +
                        desktopString(pin.name) +
                        "\n"
                        "Comment=" +
                        desktopString("FullStacked project " + pin.project) +
                        "\n"
                        "Exec=xdg-open " +
                        execArgument(pin.link) +
                        "\n"
                        "Icon=" +
                        pin.appId() +
                        "\n"
                        "Terminal=false\n"
                        "StartupWMClass=" +
                        pin.appId() +
                        "\n"
                        "Categories=Development;\n"
                        "X-FullStacked-Pin=" +
                        pin.key + "\n";

    std::string path = appsDir + "/" + pin.appId() + ".desktop";
    std::string tmp = path + ".tmp";
    {
        std::ofstream file(tmp, std::ios::trunc);
        if (!file.is_open()) {
            return {500, "could not write " + path};
        }
        file << entry;
    }
    fs::permissions(tmp,
                    fs::perms::owner_all | fs::perms::group_read |
                        fs::perms::others_read,
                    ec);
    fs::rename(tmp, path, ec);
    if (ec) return {500, "could not write " + path + ": " + ec.message()};

    return {200, pin.name + " is in the app grid: " + path};
}

std::pair<int, std::string> Pins::unpin(const std::string &key) {
    if (!validKey(key)) return {400, "no pin " + key};
    std::error_code ec;
    std::string share = dataHome();
    std::string appId = "fullstacked-" + key;
    fs::remove(share + "/applications/" + appId + ".desktop", ec);
    for (int size : iconSizes) {
        fs::remove(share + "/icons/hicolor/" + std::to_string(size) + "x" +
                       std::to_string(size) + "/apps/" + appId + ".png",
                   ec);
    }
    return {200, ""};
}
