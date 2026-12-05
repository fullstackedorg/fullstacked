#include <stdint.h>

typedef uint8_t (*Start)(char *root, char *build);
typedef bool (*Check)(uint8_t ctx);
typedef void (*Stop)(uint8_t ctx);
typedef void (*SetOnStreamData)(void *cb);
// the caller's context first: the core runs the call in that context only
typedef int (*Call)(uint8_t ctx, void *buffer, int length);
typedef void (*GetCorePayload)(uint8_t ctx, uint8_t coreType, uint32_t id,
                               void *ptr, int size);
typedef int (*StreamAttach)(uint8_t ctx);
typedef void *(*StreamRead)(uint8_t ctx, int gen, int *size);
typedef void (*StreamDetach)(uint8_t ctx, int gen);
typedef void (*FreePtr)(void *ptr);
typedef void (*SetPlatform)(char *name, int binaryCalls);
// a link from the OS, routed to one main context (see core/internal/links)
typedef int (*OpenURL)(char *link);
typedef void *(*HandleRequest)(uint8_t ctx, char *path, void *body, int length,
                               int *status, int *size);

struct CoreLib {
        Start start;
        Check check;
        Stop stop;
        SetOnStreamData setOnStreamData;
        Call call;
        GetCorePayload getCorePayload;
        StreamAttach streamAttach;
        StreamRead streamRead;
        StreamDetach streamDetach;
        FreePtr freePtr;
        SetPlatform setPlatform;
        HandleRequest handleRequest;
        OpenURL openURL;
};
