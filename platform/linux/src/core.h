#ifndef CORE_H
#define CORE_H

#include <cstdint>
#include <functional>
#include <string>
#include <vector>

class Core {
    public:
        using StreamDataCallback = std::function<void(
            uint8_t ctx, uint32_t streamId, const std::vector<uint8_t> &data)>;

        static void init();
        static uint8_t start(const std::string &root, const std::string &build);
        static uint8_t startSafe(const std::string &root,
                                 const std::string &build);
        static void startWithCtx(const std::string &root,
                                 const std::string &build, uint8_t ctxId);
        // Calls Core Fn DeepLink in ctx: the deeplink plugins of ctx receive
        // url
        // how many deeplink plugins were called, -1 for an open link when
        // no shell runs
        static int deepLink(uint8_t ctxId, const std::string &url);
        // A link from the OS: the core gives it to one main context, the one
        // whose deeplink plugin claims it. -1: no main context may take it.
        static int openURL(const std::string &url);
        // every context declined a link, on a core thread: a main window
        using OpenWindowCallback = std::function<void(const std::string &url)>;
        static void setOpenWindowCallback(OpenWindowCallback cb);
        // the window of ctx got the focus: links claimed alike go to the
        // window focused last
        static void focused(uint8_t ctxId);
        static int check(uint8_t ctxId);
        static void stop(uint8_t ctxId);
        // ctxId: the caller, its page's context (or the context a call of
        // the host goes to); the core runs a call there only
        static std::vector<uint8_t>
        callCore(uint8_t ctxId, const std::vector<uint8_t> &payload);
        // a call received on a message channel: framed is true when the
        // core put a large response on the frame stream, the reply is empty
        static std::vector<uint8_t>
        callMessage(uint8_t ctxId, const std::vector<uint8_t> &payload,
                    bool &framed);
        static void setStreamCallback(StreamDataCallback cb);

        // the platform name the page reads at /platform, binaryCalls when the
        // host reads the request bodies of POST /call and /sync
        static void setPlatform(const std::string &name, bool binaryCalls);
        struct Response {
                int status;
                std::string mimeType;
                std::vector<uint8_t> data;
        };
        // A request of the page answered by the core: static files,
        // /platform, /ctx, /bridge, POST /call and /sync, /stream/detach
        static Response request(uint8_t ctxId, const std::string &path,
                                const std::vector<uint8_t> &body);

        // Stream data of a context as binary frames for GET /stream, see
        // core/internal/frames. streamAttach returns the reader generation
        // (-1 for an unknown context), streamRead blocks until frames are
        // queued and returns them (free with freeBuffer), nullptr once the
        // reader ended.
        static int streamAttach(uint8_t ctxId);
        static void *streamRead(uint8_t ctxId, int gen, int *size);
        static void streamDetach(uint8_t ctxId, int gen);
        static void freeBuffer(void *ptr);
};

#endif
