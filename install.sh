#!/usr/bin/env bash
# ncbuilder 一键安装
#
# Termux 或 Linux 上跑：
#   curl -fsSL https://raw.githubusercontent.com/zhangjietao888/ncbuilder-beta/main/install.sh | bash
#
# 如果上面那个域名连不上（国内常见），换任一镜像：
#   curl -fsSL https://cdn.jsdelivr.net/gh/zhangjietao888/ncbuilder-beta@main/install.sh | bash
#   curl -fsSL https://ghproxy.net/https://raw.githubusercontent.com/zhangjietao888/ncbuilder-beta/main/install.sh | bash
#
# 装到哪：
#   Termux   $PREFIX/bin/nc
#   Linux    /usr/local/bin/nc（有权限时）或 ~/.local/bin/nc
#
# 装的是最新版本（releases/latest），发新版之后这条命令不用改。
# 想装指定版本：NC_VERSION=v1.2.0 sh install.sh
#
# 二进制下载走三个源，前面失败自动换下一个。
# 系统里已有 nc（netcat）时会装成 ncbuilder，不覆盖它。

set -eu

REPO="zhangjietao888/ncbuilder-beta"

info() { printf '  %s\n' "$*"; }
warn() { printf '  %s\n' "$*" >&2; }
fail() { printf '  错误：%s\n' "$*" >&2; exit 1; }

# ---- 1. 架构 ----
arch="$(uname -m)"
case "$arch" in
    aarch64|arm64) asset="nc-linux-arm64.tar.gz" ;;
    x86_64|amd64)  asset="nc-linux-amd64.tar.gz" ;;
    *) fail "不支持的架构 $arch（只提供 arm64 和 x86_64）" ;;
esac
info "架构 $arch"

# ---- 2. 下载工具 ----
# curl 优先；没有就用 wget。
# 注意 busybox wget（Alpine/Termux 常见）不支持 -T/-t 这些 GNU 选项，
# 所以 wget 分支只用最基础的参数。
have_dl=0
if command -v curl >/dev/null 2>&1; then
    dl() { curl -fL --connect-timeout 15 --max-time 300 -o "$2" "$1" 2>/dev/null; }
    have_dl=1
elif command -v wget >/dev/null 2>&1; then
    dl() { wget -q "$1" -O "$2" 2>/dev/null; }
    have_dl=1
fi

# ---- 3. 多源下载 ----
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# 用 releases/latest：GitHub 会自动指向最新那个 release，
# 所以这条安装命令在发新版本之后不用改。
# 想装指定版本：NC_VERSION=v1.2.0 sh install.sh
if [ -n "${NC_VERSION:-}" ]; then
    base="https://github.com/$REPO/releases/download/$NC_VERSION"
    info "指定版本 $NC_VERSION"
else
    base="https://github.com/$REPO/releases/latest/download"
    info "安装最新版本"
fi

sources="
$base/$asset
https://ghproxy.net/$base/$asset
https://mirror.ghproxy.com/$base/$asset
"

# 离线安装：NC_LOCAL_TARBALL=/path/to/nc.tar.gz 时跳过下载
if [ -n "${NC_LOCAL_TARBALL:-}" ]; then
    [ -f "$NC_LOCAL_TARBALL" ] || fail "NC_LOCAL_TARBALL 指向的文件不存在：$NC_LOCAL_TARBALL"
    cp "$NC_LOCAL_TARBALL" "$tmp/nc.tar.gz"
    info "使用本地文件 $NC_LOCAL_TARBALL"
    ok=1
fi

ok="${ok:-0}"
if [ "$ok" -ne 1 ]; then
[ "$have_dl" -eq 1 ] || fail "需要 curl 或 wget 才能在线下载，Termux 上先跑 pkg install curl"
for u in $sources; do
    info "尝试 $u"
    if dl "$u" "$tmp/nc.tar.gz" && [ -s "$tmp/nc.tar.gz" ]; then
        # 确认是 gzip（前两字节 1f 8b）
        magic="$(od -An -tx1 -N2 "$tmp/nc.tar.gz" 2>/dev/null | tr -d ' \n')"
        if [ "$magic" = "1f8b" ]; then
            ok=1
            info "下载完成"
            break
        fi
        warn "  文件不是 gzip，换下一个源"
    fi
done
fi
[ "$ok" -eq 1 ] || fail "所有源都下载失败，检查网络后重试"

# ---- 4. 解压 ----
command -v tar >/dev/null 2>&1 || fail "需要 tar，Termux 上先跑 pkg install tar"
tar -xzf "$tmp/nc.tar.gz" -C "$tmp" || fail "解压失败"
[ -f "$tmp/nc" ] || fail "压缩包里没有 nc"

# ---- 5. 安装位置 ----
if [ -n "${PREFIX:-}" ] && [ -w "$PREFIX/bin" ]; then
    dest="$PREFIX/bin"
elif [ -w /usr/local/bin ]; then
    dest="/usr/local/bin"
else
    dest="$HOME/.local/bin"
    mkdir -p "$dest"
fi

# nc 这个名字常被 netcat 占用。已经存在且不是我们的，就换个名字。
name="nc"
if [ -e "$dest/nc" ]; then
    if "$dest/nc" --help 2>&1 | grep -q "我的世界"; then
        rm -f "$dest/nc"
        info "旧版本已删除（直接覆盖安装）"
    else
        name="ncbuilder"
        info "$dest/nc 是系统自带的（多半是 netcat），改装成 ncbuilder"
    fi
fi

cp "$tmp/nc" "$dest/$name"
chmod 755 "$dest/$name"
info "安装到 $dest/$name"

# ---- 6. 验证 ----
if "$dest/$name" --help 2>&1 | head -3 | grep -q "我的世界"; then
    info "验证通过"
else
    warn "装好了但输出不对，手动跑一下：$dest/$name --help"
fi

# ---- 7. PATH ----
case ":$PATH:" in
    *":$dest:"*) ;;
    *)
        echo
        info "$dest 不在 PATH 里，加一行到 ~/.bashrc："
        info "  export PATH=\"$dest:\$PATH\""
        ;;
esac

echo
info "用法："
info "  $name               交互引导进服"
info "  $name --help        看参数"

# 清理旧版本：立刻删掉所有「确认是我们的程序」的旧文件，只保留本次安装的
_new="$(readlink -f "$dest/$name" 2>/dev/null || echo "$dest/$name")"
for _d in "${PREFIX:-}/bin" "$HOME/.local/bin" "/usr/local/bin"; do
  [ -d "$_d" ] || continue
  for _f in "$_d/nc" "$_d/ncbuilder" "$_d/nc.bak" "$_d/ncbuilder.bak" "$_d/nc.old" "$_d/ncbuilder.old"; do
    [ -f "$_f" ] || continue
    [ "$(readlink -f "$_f" 2>/dev/null || echo "$_f")" = "$_new" ] && continue
    case "$_f" in
      *.bak|*.old)
        # 备份文件是我们安装脚本产生的，无论内容一律删除
        rm -f "$_f" && info "已删除旧备份：$_f" ;;
      *)
        grep -aq "我的世界机器人客户端" "$_f" 2>/dev/null || continue
        rm -f "$_f" && info "已删除旧版本：$_f" ;;
    esac
  done
done
