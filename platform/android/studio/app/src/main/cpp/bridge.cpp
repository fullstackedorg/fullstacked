#include <android/log.h>
#include "bridge.h"

#include <cstring>
#include <string>
#include <vector>
#include <functional>

extern "C" {

JNIEXPORT jint JNICALL Java_org_fullstacked_Core_start
        (JNIEnv *env, jobject thiz, jstring root, jstring build) {
    const char* rootPtr = env->GetStringUTFChars(root, nullptr);
    const char* buildPtr = env->GetStringUTFChars(build, nullptr);

    uint8_t ctxId = start(const_cast<char*>(rootPtr), const_cast<char*>(buildPtr));

    env->ReleaseStringUTFChars(root, rootPtr);
    env->ReleaseStringUTFChars(build, buildPtr);

    return static_cast<jint>(ctxId);
}

JNIEXPORT jint JNICALL Java_org_fullstacked_Core_startSafe
        (JNIEnv *env, jobject thiz, jstring root, jstring build) {
    const char* rootPtr = env->GetStringUTFChars(root, nullptr);
    const char* buildPtr = env->GetStringUTFChars(build, nullptr);

    uint8_t ctxId = startSafe(const_cast<char*>(rootPtr), const_cast<char*>(buildPtr));

    env->ReleaseStringUTFChars(root, rootPtr);
    env->ReleaseStringUTFChars(build, buildPtr);

    return static_cast<jint>(ctxId);
}

JNIEXPORT void JNICALL Java_org_fullstacked_Core_startWithCtx
        (JNIEnv *env, jobject thiz, jstring root, jstring build, jint ctxId) {
    const char* rootPtr = env->GetStringUTFChars(root, nullptr);
    const char* buildPtr = env->GetStringUTFChars(build, nullptr);

    startWithCtx(const_cast<char*>(rootPtr), const_cast<char*>(buildPtr), static_cast<uint8_t>(ctxId));

    env->ReleaseStringUTFChars(root, rootPtr);
    env->ReleaseStringUTFChars(build, buildPtr);
}

JNIEXPORT jint JNICALL Java_org_fullstacked_Core_check
        (JNIEnv *env, jobject thiz, jint ctxId) {
    return check(static_cast<uint8_t>(ctxId));
}

JNIEXPORT void JNICALL Java_org_fullstacked_Core_stop
        (JNIEnv *env, jobject thiz, jint ctxId) {
    stop(static_cast<uint8_t>(ctxId));
}

JNIEXPORT jint JNICALL Java_org_fullstacked_Core_call
        (JNIEnv *env, jobject thiz, jint ctxId, jbyteArray payload) {
    int length = env->GetArrayLength(payload);
    jbyte* buffer = env->GetByteArrayElements(payload, nullptr);

    int responseSize = call(static_cast<uint8_t>(ctxId), static_cast<void*>(buffer), length);

    env->ReleaseByteArrayElements(payload, buffer, JNI_ABORT);

    return responseSize;
}

// Thread safe: the core synchronizes per context, responses are returned
// directly instead of being stored by request id.
JNIEXPORT jbyteArray JNICALL Java_org_fullstacked_Core_callWithResponse
        (JNIEnv *env, jobject thiz, jint ctxId, jbyteArray payload) {
    int length = env->GetArrayLength(payload);
    jbyte* buffer = env->GetByteArrayElements(payload, nullptr);

    int size = 0;
    void* response = callWithResponse(static_cast<uint8_t>(ctxId), static_cast<void*>(buffer), length, &size);

    env->ReleaseByteArrayElements(payload, buffer, JNI_ABORT);

    if (response == nullptr || size <= 0) {
        return env->NewByteArray(0);
    }

    jbyteArray result = env->NewByteArray(size);
    if (result != nullptr) {
        env->SetByteArrayRegion(result, 0, size, static_cast<const jbyte*>(response));
    }
    freePtr(response);

    return result;
}

// Stream data of a context as binary frames for GET /stream, see
// core/internal/frames
JNIEXPORT jint JNICALL Java_org_fullstacked_Core_streamAttach
        (JNIEnv *env, jobject thiz, jint ctxId) {
    return streamAttach(static_cast<uint8_t>(ctxId));
}

// Blocks until frames are queued, null once the reader ended
JNIEXPORT jbyteArray JNICALL Java_org_fullstacked_Core_streamRead
        (JNIEnv *env, jobject thiz, jint ctxId, jint gen) {
    int size = 0;
    void* frames = streamRead(static_cast<uint8_t>(ctxId), gen, &size);
    if (frames == nullptr || size <= 0) {
        return nullptr;
    }

    jbyteArray result = env->NewByteArray(size);
    if (result != nullptr) {
        env->SetByteArrayRegion(result, 0, size, static_cast<const jbyte*>(frames));
    }
    freePtr(frames);

    return result;
}

JNIEXPORT void JNICALL Java_org_fullstacked_Core_streamDetach
        (JNIEnv *env, jobject thiz, jint ctxId, jint gen) {
    streamDetach(static_cast<uint8_t>(ctxId), gen);
}

JNIEXPORT void JNICALL Java_org_fullstacked_Core_setPlatform
        (JNIEnv *env, jobject thiz, jstring name, jboolean binaryCalls) {
    const char* namePtr = env->GetStringUTFChars(name, nullptr);
    setPlatform(const_cast<char*>(namePtr), binaryCalls ? 1 : 0);
    env->ReleaseStringUTFChars(name, namePtr);
}

// A request of the page answered by the core: [status u16][mime type]\n[body]
JNIEXPORT jbyteArray JNICALL Java_org_fullstacked_Core_handleRequest
        (JNIEnv *env, jobject thiz, jint ctxId, jstring path) {
    const char* pathPtr = env->GetStringUTFChars(path, nullptr);
    int status = 0;
    int size = 0;
    void* response = handleRequest(static_cast<uint8_t>(ctxId), const_cast<char*>(pathPtr), nullptr, 0, &status, &size);
    env->ReleaseStringUTFChars(path, pathPtr);

    jbyteArray result = env->NewByteArray(size + 2);
    if (result != nullptr) {
        jbyte statusBytes[2] = {static_cast<jbyte>(status >> 8), static_cast<jbyte>(status & 0xFF)};
        env->SetByteArrayRegion(result, 0, 2, statusBytes);
        if (response != nullptr && size > 0) {
            env->SetByteArrayRegion(result, 2, size, static_cast<const jbyte*>(response));
        }
    }
    if (response != nullptr) {
        freePtr(response);
    }
    return result;
}

// A call received on a message channel: null when the core put a large
// response on the frame stream
JNIEXPORT jbyteArray JNICALL Java_org_fullstacked_Core_callMessage
        (JNIEnv *env, jobject thiz, jint ctxId, jbyteArray payload) {
    int length = env->GetArrayLength(payload);
    jbyte* buffer = env->GetByteArrayElements(payload, nullptr);

    int size = 0;
    void* response = callMessage(static_cast<uint8_t>(ctxId), static_cast<void*>(buffer), length, &size);

    env->ReleaseByteArrayElements(payload, buffer, JNI_ABORT);

    if (size < 0) {
        return nullptr;
    }
    if (response == nullptr || size == 0) {
        return env->NewByteArray(0);
    }

    jbyteArray result = env->NewByteArray(size);
    if (result != nullptr) {
        env->SetByteArrayRegion(result, 0, size, static_cast<const jbyte*>(response));
    }
    freePtr(response);

    return result;
}

JNIEXPORT jbyteArray JNICALL Java_org_fullstacked_Core_getCorePayload
        (JNIEnv *env, jobject thiz, jint ctx, jint coreType, jint id, jint size) {
    jbyteArray response = env->NewByteArray(size);
    if (size <= 0 || response == nullptr) {
        return response;
    }

    jbyte* ptr = static_cast<jbyte*>(env->GetPrimitiveArrayCritical(response, nullptr));
    if (ptr != nullptr) {
        getCorePayload(
            static_cast<uint8_t>(ctx),
            static_cast<uint8_t>(coreType),
            static_cast<uint32_t>(id),
            static_cast<void*>(ptr),
            size
        );
        env->ReleasePrimitiveArrayCritical(response, ptr, 0);
    }

    return response;
}

#include <mutex>

JavaVM* javaVm;

struct CallbackResponder {
    jobject activity;
    jclass cls;
    jint id;
};
std::vector<CallbackResponder> responders = {};
std::mutex respondersMutex;

void streamDataCallback(uint8_t ctx, uint32_t id, int size) {
    std::vector<CallbackResponder> respondersCopy;
    {
        std::lock_guard<std::mutex> lock(respondersMutex);
        respondersCopy = responders;
    }

    __android_log_print(ANDROID_LOG_VERBOSE, "org.fullstacked.core", "streamDataCallback responders count [%zu]", respondersCopy.size());

    for (const CallbackResponder& responder : respondersCopy) {
        JNIEnv *env = nullptr;
        if (javaVm->AttachCurrentThread(&env, nullptr) == JNI_OK) {
            jmethodID methodid = env->GetMethodID(responder.cls, "onStreamData", "(III)V");
            if (methodid != nullptr) {
                env->CallVoidMethod(responder.activity, methodid, static_cast<jint>(ctx), static_cast<jint>(id), static_cast<jint>(size));
            }
        }
    }
}

JNIEXPORT void JNICALL Java_org_fullstacked_Core_setOnStreamData
        (JNIEnv *env, jobject thiz) {
    __android_log_print(ANDROID_LOG_VERBOSE, "org.fullstacked.core", "setOnStreamData");
    setOnStreamData(reinterpret_cast<void*>(streamDataCallback));
}

JNIEXPORT jint JNICALL Java_org_fullstacked_Core_openURL
        (JNIEnv *env, jobject thiz, jstring link) {
    const char *chars = env->GetStringUTFChars(link, nullptr);
    std::string copy(chars);
    env->ReleaseStringUTFChars(link, chars);
    return openURL(const_cast<char*>(copy.c_str()));
}

// Core.onOpenWindow, looked up on a Java thread: a core thread finds only
// the system classes
jclass coreClass = nullptr;
jmethodID onOpenWindowMethod = nullptr;

// every context declined a link: Core.onOpenWindow opens a main window
void openWindowCallback(char *link) {
    JNIEnv *env = nullptr;
    if (coreClass == nullptr || javaVm->AttachCurrentThread(&env, nullptr) != JNI_OK) return;
    jstring url = env->NewStringUTF(link);
    env->CallStaticVoidMethod(coreClass, onOpenWindowMethod, url);
    env->DeleteLocalRef(url);
}

JNIEXPORT void JNICALL Java_org_fullstacked_Core_setOnOpenWindow
        (JNIEnv *env, jobject thiz) {
    if (coreClass == nullptr) {
        coreClass = (jclass)(env->NewGlobalRef(env->FindClass("org/fullstacked/Core")));
        onOpenWindowMethod = env->GetStaticMethodID(coreClass, "onOpenWindow", "(Ljava/lang/String;)V");
    }
    setOnOpenWindow(reinterpret_cast<void*>(openWindowCallback));
}

JNIEXPORT jint JNI_OnLoad(JavaVM* vm, void* reserved) {
    __android_log_print(ANDROID_LOG_VERBOSE, "org.fullstacked.core", "onLoad");
    javaVm = vm;
    setOnStreamData(reinterpret_cast<void*>(streamDataCallback));
    return JNI_VERSION_1_6;
}

JNIEXPORT void JNICALL Java_org_fullstacked_MainActivity_addCallback
        (JNIEnv * env, jobject thiz, jint id) {
    __android_log_print(ANDROID_LOG_VERBOSE, "org.fullstacked.core", "add callback");

    CallbackResponder responder{
        env->NewGlobalRef(thiz),
        (jclass)(env->NewGlobalRef(env->FindClass("org/fullstacked/MainActivity"))),
        id
    };

    std::lock_guard<std::mutex> lock(respondersMutex);
    responders.push_back(responder);
}

JNIEXPORT void JNICALL Java_org_fullstacked_MainActivity_removeCallback
        (JNIEnv * env, jobject thiz, jint id) {
    __android_log_print(ANDROID_LOG_VERBOSE, "org.fullstacked.core", "remove callback");

    std::lock_guard<std::mutex> lock(respondersMutex);
    for (size_t i = 0; i < responders.size(); i++) {
        if (responders.at(i).id == id) {
            env->DeleteGlobalRef(responders.at(i).activity);
            env->DeleteGlobalRef(responders.at(i).cls);
            responders.erase(responders.begin() + i);
            return;
        }
    }
}

}