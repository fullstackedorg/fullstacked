SHELL := /bin/bash
OUT = $(CURDIR)/../bin

# TypeScript's compiler is compiled in from the core/typescript submodule: put the
# bridge into it first (core/build/typescript/link.mjs, CLI2-9).
$(shell node $(CURDIR)/typescript/link.mjs 1>&2)

MACOSX_DEPLOYMENT_TARGET ?= 15.0
IPHONEOS_DEPLOYMENT_TARGET ?= 15.0

# Reproducible builds: the same commit builds the same bytes in any folder (see
# docs/reproducible-builds.md). -trimpath keeps local paths out of every binary and
# -buildvcs=false leaves out git's dirty flag (process/version.json already has the
# commit); the npm shared libraries are also stripped of their symbol table and DWARF
# (Go stack traces still name functions) and get an empty build id.
GO_TRIM = -trimpath -buildvcs=false
GO_STRIP = -trimpath -buildvcs=false -ldflags="-s -w -buildid="

###### MacOS #######

darwin-x64-shared:
	CGO_ENABLED=1 \
	GOOS=darwin \
	GOARCH=amd64 \
	SDK=macosx \
	MACOSX_DEPLOYMENT_TARGET=$(MACOSX_DEPLOYMENT_TARGET) \
	CC=$(CURDIR)/apple-clang.sh \
	CGO_CFLAGS="-target x86_64-apple-macos$(MACOSX_DEPLOYMENT_TARGET) -mmacosx-version-min=$(MACOSX_DEPLOYMENT_TARGET)" \
	go build $(GO_STRIP) -buildmode=c-shared -o $(OUT)/darwin-x64.so -v ..

darwin-x64-static:
	CGO_ENABLED=1 \
	GOOS=darwin \
	GOARCH=amd64 \
	SDK=macosx \
	MACOSX_DEPLOYMENT_TARGET=$(MACOSX_DEPLOYMENT_TARGET) \
	CC=$(CURDIR)/apple-clang.sh \
	CGO_CFLAGS="-target x86_64-apple-macos$(MACOSX_DEPLOYMENT_TARGET) -mmacosx-version-min=$(MACOSX_DEPLOYMENT_TARGET)" \
	go build $(GO_TRIM) -buildmode=c-archive -o $(OUT)/darwin-x64.a -v ..

darwin-arm64-shared:
	CGO_ENABLED=1 \
	GOOS=darwin \
	GOARCH=arm64 \
	SDK=macosx \
	MACOSX_DEPLOYMENT_TARGET=$(MACOSX_DEPLOYMENT_TARGET) \
	CC=$(CURDIR)/apple-clang.sh \
	CGO_CFLAGS="-target arm64-apple-macos$(MACOSX_DEPLOYMENT_TARGET) -mmacosx-version-min=$(MACOSX_DEPLOYMENT_TARGET)" \
	go build $(GO_STRIP) -buildmode=c-shared -o $(OUT)/darwin-arm64.so -v ..

darwin-arm64-static:
	CGO_ENABLED=1 \
	GOOS=darwin \
	GOARCH=arm64 \
	SDK=macosx \
	MACOSX_DEPLOYMENT_TARGET=$(MACOSX_DEPLOYMENT_TARGET) \
	CC=$(CURDIR)/apple-clang.sh \
	CGO_CFLAGS="-target arm64-apple-macos$(MACOSX_DEPLOYMENT_TARGET) -mmacosx-version-min=$(MACOSX_DEPLOYMENT_TARGET)" \
	go build $(GO_TRIM) -buildmode=c-archive -o $(OUT)/darwin-arm64.a -v ..

darwin-static: darwin-x64-static darwin-arm64-static
	lipo $(OUT)/darwin-x64.a $(OUT)/darwin-arm64.a -create -output $(OUT)/darwin.a
	cp $(OUT)/darwin-arm64.h $(OUT)/darwin.h

###### iOS/iPadOS #######

ios-arm64:
	CGO_ENABLED=1 \
	GOOS=ios \
	GOARCH=arm64 \
	SDK=iphoneos \
	IPHONEOS_DEPLOYMENT_TARGET=$(IPHONEOS_DEPLOYMENT_TARGET) \
	CC=$(CURDIR)/apple-clang.sh \
	CGO_CFLAGS="-target arm64-apple-ios$(IPHONEOS_DEPLOYMENT_TARGET) -miphoneos-version-min=$(IPHONEOS_DEPLOYMENT_TARGET)" \
	go build $(GO_TRIM) -buildmode=c-archive -tags ios  -o $(OUT)/ios-arm64.a -v ..

###### Android #######

ANDROID_OUT = $(CURDIR)/../../platform/android/studio/app/src/main/cpp/core
NDK_VERSION = 29.0.14206865

android-arm:
	mkdir -p $(ANDROID_OUT)/armeabi-v7a && \
	CGO_ENABLED=1 \
	GOOS=android \
	GOARCH=arm \
	CGO_LDFLAGS="-Wl,-soname,libcore.so" \
	CC=~/Library/Android/sdk/ndk/$(NDK_VERSION)/toolchains/llvm/prebuilt/darwin-x86_64/bin/armv7a-linux-androideabi35-clang \
	go build $(GO_TRIM) -buildmode=c-shared -o $(ANDROID_OUT)/armeabi-v7a/libcore.so -v ..

android-arm64:
	mkdir -p $(ANDROID_OUT)/arm64-v8a && \
	CGO_ENABLED=1 \
	GOOS=android \
	GOARCH=arm64 \
	CGO_LDFLAGS="-Wl,-soname,libcore.so" \
	CC=~/Library/Android/sdk/ndk/${NDK_VERSION}/toolchains/llvm/prebuilt/darwin-x86_64/bin/aarch64-linux-android35-clang \
	go build $(GO_TRIM) -buildmode=c-shared -o $(ANDROID_OUT)/arm64-v8a/libcore.so -v .. 

android-x64:
	mkdir -p $(ANDROID_OUT)/x86_64 && \
	CGO_ENABLED=1 \
	GOOS=android \
	GOARCH=amd64 \
	CGO_LDFLAGS="-Wl,-soname,libcore.so" \
	CC=~/Library/Android/sdk/ndk/${NDK_VERSION}/toolchains/llvm/prebuilt/darwin-x86_64/bin/x86_64-linux-android35-clang \
	go build $(GO_TRIM) -buildmode=c-shared -o $(ANDROID_OUT)/x86_64/libcore.so -v .. 

android: android-arm android-arm64 android-x64

###### Linux #######

linux-x64-shared:
	CGO_ENABLED=1 \
	GOOS=linux \
	GOARCH=amd64 \
	CC=x86_64-linux-gnu-gcc \
	go build $(GO_STRIP) -buildmode=c-shared -o $(OUT)/linux-x64.so -v ..

linux-arm64-shared:
	CGO_ENABLED=1 \
	GOOS=linux \
	GOARCH=arm64 \
	CC=aarch64-linux-gnu-gcc \
	go build $(GO_STRIP) -buildmode=c-shared -o $(OUT)/linux-arm64.so -v ..

linux-x64-static:
	CGO_ENABLED=1 \
	GOOS=linux \
	GOARCH=amd64 \
	CC=x86_64-linux-gnu-gcc \
	go build $(GO_TRIM) -buildmode=c-archive -o $(OUT)/linux-x64.a -v ..

linux-arm64-static:
	CGO_ENABLED=1 \
	GOOS=linux \
	GOARCH=arm64 \
	CC=aarch64-linux-gnu-gcc \
	go build $(GO_TRIM) -buildmode=c-archive -o $(OUT)/linux-arm64.a -v ..

###### Clean #######

clean: 
	rm -rf $(OUT) && \
	go clean -cache