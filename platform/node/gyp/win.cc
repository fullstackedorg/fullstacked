#include "./win.h"
#include <windows.h>

CoreLib loadLibrary(std::string libPath) {
    HINSTANCE coreLib = LoadLibrary(libPath.c_str());

    CoreLib lib = {
        (Start)GetProcAddress(coreLib, "start"),
        (Check)GetProcAddress(coreLib, "check"),
        (Stop)GetProcAddress(coreLib, "stop"),
        (SetOnStreamData)GetProcAddress(coreLib, "setOnStreamData"),
        (Call)GetProcAddress(coreLib, "call"),
        (GetCorePayload)GetProcAddress(coreLib, "getCorePayload"),
        (StreamAttach)GetProcAddress(coreLib, "streamAttach"),
        (StreamRead)GetProcAddress(coreLib, "streamRead"),
        (StreamDetach)GetProcAddress(coreLib, "streamDetach"),
        (FreePtr)GetProcAddress(coreLib, "freePtr"),
        (SetPlatform)GetProcAddress(coreLib, "setPlatform"),
        (HandleRequest)GetProcAddress(coreLib, "handleRequest"),
        (OpenURL)GetProcAddress(coreLib, "openURL"),
    };

    return lib;
}
