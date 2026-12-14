#!/usr/bin/env bash
# ncbuilder 一键安装（测试版）
#
# Termux 或 Linux 上跑：
#   curl -fsSL https://raw.githubusercontent.com/zhangjietao888/ncbuilder-beta/main/install.sh | bash
#
# 如果上面那个域名连不上（国内常见），换任一镜像：
#   curl -fsSL https://cdn.jsdelivr.net/gh/zhangjietao888/ncbuilder-beta@main/install.sh | bash
#   curl -fsSL https://ghproxy.net/https://raw.githubusercontent.com/zhangjietao888/ncbuilder-beta/main/install.sh | bash
#
# 装到哪：
#   Termux   $PREFIX/bin/nc-beta
#   Linux    /usr/local/bin/nc-beta（有权限时）或 ~/.local/bin/nc-beta
#
# 装的是最新版本（releases/latest），发新版之后这条命令不用改。
# 想装指定版本：NC_VERSION=v1.0.6-beta6 sh install.sh
#
# ---------------------------------------------------------------------------
# 稳定版 vs 测试版
#
#   稳定版            仓库 ncbuilder        命令名 nc
#                      curl -fsSL https://raw.githubusercontent.com/zhangjietao888/ncbuilder/main/install.sh | bash
#
#   测试版（本脚本）  仓库 ncbuilder-beta   命令名 nc-beta
#
# 两个可以同时装，互不覆盖 —— 稳定版天天用，测试版拿来试新功能。
# 更新时各跑各的命令，不会串。
# ---------------------------------------------------------------------------

set -eu

REPO="zhangjietao888/ncbuilder-beta"
BIN_NAME="nc-beta"
# nc-beta 不会和 netcat 撞名，但仍然留一个别名兜底
ALT_NAME="ncbuilder-beta"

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
info "架构 $arch（测试版）"

# ---- 2. 下载工具 ----
# curl 优先；没有就用 wget。
# 注意 busybox wget（Alpine/Termux 常见）不支持 -T/-t 这些 GNU 选项，
# 所以 wget 分支只用最基础的参数。
if command -v curl >/dev/null 2>&1; then
    dl() { curl -fL --connect-timeout 15 --max-time 300 -o "$2" "$1" 2>/dev/null; }
elif command -v wget >/dev/null 2>&1; then
    dl() { wget -q "$1" -O "$2" 2>/dev/null; }
else
    fail "需要 curl 或 wget，Termux 上先跑 pkg install curl"
fi

# ---- 3. 多源下载 ----
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# 用 releases/latest：GitHub 会自动指向最新那个 release，
# 所以这条安装命令在发新版本之后不用改。
# 想装指定版本：NC_VERSION=v1.0.6-beta6 sh install.sh
if [ -n "${NC_VERSION:-}" ]; then
    base="https://github.com/$REPO/releases/download/$NC_VERSION"
    info "指定版本 $NC_VERSION"
else
    base="https://github.com/$REPO/releases/latest/download"
    info "安装最新测试版"
fi

sources="
$base/$asset
https://ghproxy.net/$base/$asset
https://mirror.ghproxy.com/$base/$asset
"

# 离线安装：NC_LOCAL_TARBALL=/path/to/nc.tar.gz 时跳过下载
ok=0
if [ -n "${NC_LOCAL_TARBALL:-}" ]; then
    [ -f "$NC_LOCAL_TARBALL" ] || fail "NC_LOCAL_TARBALL 指向的文件不存在：$NC_LOCAL_TARBALL"
    cp "$NC_LOCAL_TARBALL" "$tmp/nc.tar.gz"
    info "使用本地文件 $NC_LOCAL_TARBALL"
    ok=1
fi

if [ "$ok" -ne 1 ]; then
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

# ---- 6. 清掉同目录下的旧版本 ----
#
# 为什么要在装之前清：命令名有好几个（nc / nc-beta / ncbuilder），
# 目录里同时躺着两个的时候，用户敲老名字就会跑到老版本上，
# 以为更新没生效 —— 这正是「装了 beta6，敲 nc 却是 beta4」的成因。
#
# 只删我们的（--help 里带"我的世界"），不碰系统的 netcat。
# .bak 是历次安装留下的备份，一并删掉，免得以后又翻出来跑。
clean_old() {
    echo
    info "清理同目录下的旧版本："
    removed=0
    for old in nc ncbuilder nc-beta ncbuilder-beta; do
        for f in "$dest/$old" "$dest/$old.bak"; do
            [ -e "$f" ] || continue
            [ -L "$f" ] && continue
            # 确认是我们的程序：--help 前几行认得出"我的世界"
            if "$f" --help 2>/dev/null | head -3 | grep -q "我的世界"; then
                rm -f "$f"
                info "  删除 $f"
                removed=$((removed + 1))
            fi
        done
    done
    [ "$removed" -gt 0 ] || info "  （没有需要清理的）"
}

# 装之前先把这个目录里所有旧版本清掉。
clean_old

# nc-beta 正常不会撞名，兜一层：被别的程序占了就换别名。
name="$BIN_NAME"
if [ -e "$dest/$BIN_NAME" ]; then
    name="$ALT_NAME"
    info "$dest/$BIN_NAME 被别的程序占用，改装成 $ALT_NAME"
fi

cp "$tmp/nc" "$dest/$name"
chmod 755 "$dest/$name"
info "安装到 $dest/$name"

# ---- 7. 验证 ----
if "$dest/$name" --help 2>&1 | head -3 | grep -q "我的世界"; then
    ver="$("$dest/$name" -v 2>&1 | head -1 | tr -d '\r')"
    info "验证通过：$ver"
else
    warn "装好了但输出不对，手动跑一下：$dest/$name --help"
fi

# ---- 8. PATH ----
case ":$PATH:" in
    *":$dest:"*) ;;
    *)
        echo
        info "$dest 不在 PATH 里，加一行到 ~/.bashrc："
        info "  export PATH=\"$dest:\$PATH\""
        ;;
esac

# ---- 9. 报告系统里所有 nc* 的版本 ----
#
# 为什么需要：命令名可以有多份（nc / nc-beta / ncbuilder），装完只报自己那份
# 不够 —— 用户敲的是老名字的话，看到的还是老版本，会以为更新没生效。
# 这里把所有同名命令都列出来，谁的版本旧一眼就能看见。
scan_installed() {
    echo
    info "系统里的 nc 相关命令："
    found=0
    for cand in nc ncbuilder nc-beta ncbuilder-beta; do
        p=""
        if [ -x "$dest/$cand" ]; then
            p="$dest/$cand"
        else
            q="$(command -v "$cand" 2>/dev/null || true)"
            [ -n "$q" ] && p="$q"
        fi
        [ -n "$p" ] || continue
        found=1
        ver="$("$p" -v 2>/dev/null | head -1 | tr -d '\r')"
        [ -n "$ver" ] || ver="（版本未知）"
        info "  $(printf '%-12s' "$cand") $ver"
        info "  $(printf '%-12s' '') $p"
    done
    [ "$found" -eq 1 ] || info "  （没有找到）"
}

scan_installed

# 历史污染检查：老版 install.sh 曾经把测试版装成 nc，
# 导致「敲 nc 看到的是 beta 号」。这种情况明确指出来怎么回事、怎么清。
ncpath=""
if [ -x "$dest/nc" ]; then ncpath="$dest/nc"; else ncpath="$(command -v nc 2>/dev/null || true)"; fi
if [ -n "$ncpath" ]; then
    ncver="$("$ncpath" -v 2>/dev/null | head -1 | tr -d '\r')"
    case "$ncver" in
        *beta*)
            echo
            warn "注意：$ncpath 装的是测试版（$ncver），但它在稳定版的命令名下。"
            warn "      这是早期 install.sh 造成的：那时还没有 nc-beta 这个名字。"
            warn "      想让 nc 回到稳定版，先删掉它再装稳定版："
            warn "        rm $ncpath"
            warn "        curl -fsSL https://raw.githubusercontent.com/zhangjietao888/ncbuilder/main/install.sh | bash"
            ;;
    esac
fi

echo
info "用法："
info "  $name               交互引导进服"
info "  $name --help        看参数"
echo
info "稳定版（命令名 nc）用另一条命令装："
info "  curl -fsSL https://raw.githubusercontent.com/zhangjietao888/ncbuilder/main/install.sh | bash"
echo
info "两个版本的凭据目录是共用的（~/.config/nc 或 %APPDATA%\\nc），"
info "登录一次就行，不用重复登录。"
