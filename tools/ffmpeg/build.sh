#!/bin/bash
# build.sh <os>-<arch> <out>: the minimal LGPL ffmpeg that video.js runs,
# cross-built on linux x64 with zig as the C toolchain. os: linux darwin
# windows, arch: x64 arm64. Needs curl make ninja nasm pkg-config python3.
# This script with the sources below is the complete corresponding source of
# every published binary.
set -euo pipefail

ZIG=https://files.pythonhosted.org/packages/py3/z/ziglang/ziglang-0.17.1-py3-none-manylinux_2_12_x86_64.manylinux2010_x86_64.musllinux_1_1_x86_64.whl
ZIG_SHA=ea6cc5d87b033cf0aedfbc8f9549a908cae6c50ac31f1698188fa48a74524b54
# Older meson, as in Ubuntu 24.04, does not know zig's linker.
MESON=https://files.pythonhosted.org/packages/py3/m/meson/meson-1.12.1-py3-none-any.whl
MESON_SHA=930bc7542cbd9f57009e182fd014eba48cf1a0180a7b9006d2d32d8f168d8b02
FFMPEG=https://ffmpeg.org/releases/ffmpeg-9.1.tar.xz
FFMPEG_SHA=1a4d394ae63d190a526cd052eb4415c156b5c5e2df37efab41a7de0b8fde2433
DAV1D=https://downloads.videolan.org/pub/videolan/dav1d/1.5.5/dav1d-1.5.5.tar.xz
DAV1D_SHA=ca96b1d0ba3f01f55de7231d775892b64994ba061aaeeaaa4f662a390b3abf9e

case $1 in
  linux-x64) zt=x86_64-linux-musl sys=linux cpu=x86_64 tos=linux ;;
  linux-arm64) zt=aarch64-linux-musl sys=linux cpu=aarch64 tos=linux ;;
  darwin-x64) zt=x86_64-macos.13.0 sys=darwin cpu=x86_64 tos=darwin ;;
  darwin-arm64) zt=aarch64-macos.13.0 sys=darwin cpu=aarch64 tos=darwin ;;
  windows-x64) zt=x86_64-windows-gnu sys=windows cpu=x86_64 tos=mingw32 ;;
  windows-arm64) zt=aarch64-windows-gnu sys=windows cpu=aarch64 tos=mingw32 ;;
  *) echo "unknown target $1" >&2; exit 1 ;;
esac
out=$(realpath -m "$2")
w=$(mktemp -d)
trap 'rm -rf "$w"' EXIT
cd "$w"

fetch() {
  curl -fsSL --retry 3 -o "$3" "$1"
  echo "$2  $3" | sha256sum -c --quiet
}
fetch $ZIG $ZIG_SHA zig.whl
fetch $MESON $MESON_SHA meson.whl
fetch $FFMPEG $FFMPEG_SHA ffmpeg.tar.xz
fetch $DAV1D $DAV1D_SHA dav1d.tar.xz
unzip() { python3 -c 'import sys, zipfile; zipfile.ZipFile(sys.argv[1]).extractall(sys.argv[2])' $1.whl $1; }
unzip zig
unzip meson
chmod +x zig/ziglang/zig
mkdir ffmpeg dav1d bin prefix
tar -xf ffmpeg.tar.xz -C ffmpeg --strip-components 1
tar -xf dav1d.tar.xz -C dav1d --strip-components 1

# zig's lld takes neither darwin's -dynamic nor mingw's --pic-executable.
z=$w/zig/ziglang/zig
cat > bin/cc <<EOF
#!/bin/bash
a=()
for x in "\$@"; do
  case "\$x" in
    -dynamic|-Wl,-dynamic) ;;
    -Wl,-dynamic,*) a+=("-Wl,\${x#-Wl,-dynamic,}") ;;
    -Wl,*--pic-executable*) x=\${x//--pic-executable,/}; x=\${x//,--pic-executable/}; [ "\$x" != -Wl,--pic-executable ] && a+=("\$x") ;;
    *) a+=("\$x") ;;
  esac
done
exec $z cc -target $zt "\${a[@]}"
EOF
printf '#!/bin/sh\nexec %s c++ -target %s "$@"\n' $z $zt > bin/c++
printf '#!/bin/sh\nexec %s cc "$@"\n' $z > bin/hostcc
printf '#!/bin/sh\nexec %s ar "$@"\n' $z > bin/ar
printf '#!/bin/sh\nexec %s ranlib "$@"\n' $z > bin/ranlib
# zig has no nm. configure asks nm only for the C symbol prefix.
p=; [ $sys = darwin ] && p=_
printf '#!/bin/sh\necho "0000000000000000 D %sff_extern"\n' $p > bin/nm
chmod +x bin/*
export PATH=$w/bin:$PATH

cat > cross.txt <<EOF
[binaries]
c = 'cc'
cpp = 'c++'
ar = 'ar'
ranlib = 'ranlib'
[host_machine]
system = '$sys'
cpu_family = '$cpu'
cpu = '$cpu'
endian = 'little'
EOF
export PYTHONPATH=$w/meson
python3 -m mesonbuild.mesonmain setup dav1d/build dav1d --cross-file cross.txt --prefix=$w/prefix --libdir=lib --default-library=static --buildtype=release \
  -Denable_tools=false -Denable_tests=false -Denable_examples=false
ninja -C dav1d/build install

# macOS executables cannot be fully static.
ld="-static -s"; [ $sys = darwin ] && ld=-s
cd ffmpeg
PKG_CONFIG_PATH=$w/prefix/lib/pkgconfig ./configure --enable-cross-compile --target-os=$tos --arch=$cpu \
  --cc=cc --cxx=c++ --host-cc=hostcc --ar=ar --ranlib=ranlib --nm=nm --pkg-config=pkg-config --pkg-config-flags=--static \
  --optflags=-O2 --extra-cflags="-I$w/prefix/include" --extra-ldflags="$ld -L$w/prefix/lib" --disable-stripping \
  --disable-everything --disable-gpl --disable-nonfree --disable-autodetect --disable-doc --disable-debug --disable-network \
  --disable-ffplay --disable-ffprobe --disable-swresample \
  --enable-libdav1d --enable-protocol=file --enable-indev=lavfi \
  --enable-demuxer=mov,matroska,avi,rawvideo --enable-muxer=image2,mov,null,rawvideo \
  --enable-parser=h264,hevc,vp8,vp9,av1,mpeg4video,mjpeg \
  --enable-decoder=h264,hevc,vp8,vp9,libdav1d,mpeg4,prores,mjpeg,qtrle,rawvideo,wrapped_avframe \
  --enable-encoder=mjpeg,rawvideo \
  --enable-filter=select,showinfo,crop,scale,pad,tile,format,null,testsrc
bin=ffmpeg; [ $sys = windows ] && bin=ffmpeg.exe
make -j"$(nproc)" $bin
cp $bin "$out"
