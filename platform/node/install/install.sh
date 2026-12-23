#!/bin/sh
# Installs the FullStacked CLI on macOS and Linux, no Node.js needed:
#
#   curl -fsSL https://files.fullstacked.org/install.sh | bash
#   curl -fsSL https://files.fullstacked.org/install.sh | bash -s -- --beta
#
#   --beta              the latest beta (default: the latest stable release)
#   --version <V>       a given version, such as 1.0.2-1950
#   --no-modify-path    don't add ~/.fullstacked/bin to the PATH (CI, agents)
#
# FULLSTACKED_INSTALL moves the folder (default ~/.fullstacked). Each version
# is kept in <folder>/versions/<V>, <folder>/bin/fullstacked links to the last
# one installed. Running this again updates. To uninstall, delete the folder
# (and its line in your shell profile).
set -eu

download="${FULLSTACKED_DOWNLOAD:-https://files.fullstacked.org}"
dir="${FULLSTACKED_INSTALL:-$HOME/.fullstacked}"
channel=release
version=""
modify_path=1

fail() {
    echo "error: $*" >&2
    exit 1
}

while [ $# -gt 0 ]; do
    case "$1" in
        --beta) channel=beta ;;
        --version)
            [ $# -gt 1 ] || fail "--version needs a version, such as 1.0.2-1950"
            version="$2"
            shift
            ;;
        --version=*) version="${1#--version=}" ;;
        --no-modify-path) modify_path=0 ;;
        *) fail "unknown option $1 (--beta, --version <V>, --no-modify-path)" ;;
    esac
    shift
done

command -v curl >/dev/null || fail "curl is needed"
command -v tar >/dev/null || fail "tar is needed"

# 1. The platform
case "$(uname -s)" in
    Darwin) os=darwin ;;
    Linux) os=linux ;;
    *) fail "$(uname -s) isn't supported: macOS and Linux only (on Windows, use install.ps1)" ;;
esac
case "$(uname -m)" in
    x86_64 | amd64) arch=x64 ;;
    arm64 | aarch64) arch=arm64 ;;
    *) fail "$(uname -m) isn't supported: x64 and arm64 only" ;;
esac
# a shell running under Rosetta reports x86_64 on an Apple silicon Mac
if [ "$os" = darwin ] && [ "$arch" = x64 ] &&
    [ "$(sysctl -n sysctl.proc_translated 2>/dev/null)" = 1 ]; then
    arch=arm64
fi
if [ "$os" = linux ] && (ldd --version 2>&1 || true) | grep -qi musl; then
    fail "musl Linux (such as Alpine) isn't supported: the CLI's Node.js needs glibc"
fi
target="$os-$arch"

# 2. The version
if [ -z "$version" ]; then
    version=$(curl -fsSL "$download/releases/$channel.txt") ||
        fail "can't read $download/releases/$channel.txt"
    version=$(printf %s "$version" | tr -d '[:space:]')
    # the CLI ships from 1.0.2 on: a stable release before it has no archive
    if [ "$channel" = release ] && ! curl -fsI -o /dev/null \
        "$download/releases/$version/fullstacked-cli-$version-$target.tar.gz.sha256"; then
        echo "FullStacked $version has no CLI archive: installing the latest beta"
        version=$(curl -fsSL "$download/releases/beta.txt" | tr -d '[:space:]') ||
            fail "can't read $download/releases/beta.txt"
    fi
fi
case "$version" in
    *[!0-9A-Za-z.-]* | "") fail "invalid version '$version'" ;;
esac

# 3. Download and check. macOS's tar reads .tar.xz itself, Linux's needs xz.
if [ "$os" = darwin ] || command -v xz >/dev/null; then
    format=tar.xz
else
    format=tar.gz
fi
name="fullstacked-cli-$version-$target"
url="$download/releases/$version/$name.$format"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "Installing FullStacked CLI $version ($target)"
curl -fSL --progress-bar -o "$tmp/$name.$format" "$url" ||
    fail "can't download $url"
curl -fsSL -o "$tmp/$name.$format.sha256" "$url.sha256" ||
    fail "can't download $url.sha256"

if command -v sha256sum >/dev/null; then
    actual=$(sha256sum "$tmp/$name.$format" | cut -d ' ' -f 1)
else
    actual=$(shasum -a 256 "$tmp/$name.$format" | cut -d ' ' -f 1)
fi
expected=$(cut -d ' ' -f 1 <"$tmp/$name.$format.sha256")
[ "$actual" = "$expected" ] ||
    fail "$name.$format doesn't match its checksum (expected $expected, got $actual)"

# 4. Unpack into versions/<V>, then point bin/fullstacked at it
mkdir -p "$dir/versions" "$dir/bin"
tar -xf "$tmp/$name.$format" -C "$tmp"
rm -rf "${dir:?}/versions/$version"
mv "$tmp/$name" "$dir/versions/$version"
ln -sfn "$dir/versions/$version/bin/fullstacked" "$dir/bin/fullstacked"

# 5. The PATH
bin="$dir/bin"
case ":$PATH:" in
    *":$bin:"*) modify_path=0 ;;
esac
if [ "$modify_path" = 1 ]; then
    case "$(basename "${SHELL:-sh}")" in
        zsh)
            profile="${ZDOTDIR:-$HOME}/.zshrc"
            line="export PATH=\"$bin:\$PATH\""
            ;;
        bash)
            if [ "$os" = darwin ]; then
                profile="$HOME/.bash_profile"
            else
                profile="$HOME/.bashrc"
            fi
            line="export PATH=\"$bin:\$PATH\""
            ;;
        fish)
            profile="$HOME/.config/fish/conf.d/fullstacked.fish"
            line="fish_add_path \"$bin\""
            ;;
        *)
            profile="$HOME/.profile"
            line="export PATH=\"$bin:\$PATH\""
            ;;
    esac
    mkdir -p "$(dirname "$profile")"
    if ! grep -qsF "$line" "$profile"; then
        printf '\n# FullStacked CLI\n%s\n' "$line" >>"$profile"
        echo "Added $bin to the PATH in $profile"
    fi
    echo "Open a new terminal to use fullstacked, or run: $line"
fi

# 6. Check. A minimal Linux (a container) may miss a library of the CLI's Node.js.
if ! "$bin/fullstacked" --version; then
    if [ "$os" = linux ] && ! "$dir/versions/$version/lib/node/node" --version >/dev/null 2>&1; then
        if command -v apt-get >/dev/null; then
            install="apt-get install libatomic1"
        elif command -v dnf >/dev/null; then
            install="dnf install libatomic"
        else
            install="your package manager"
        fi
        fail "a library that Node.js needs is missing. If it is libatomic, install it with: $install"
    fi
    fail "fullstacked is installed but doesn't start"
fi
