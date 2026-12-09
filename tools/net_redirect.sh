#!/system/bin/sh
# 在 Android root shell（Shizuku/KernelSU）里执行：把「游戏进程」的 UDP 18073 重定向到本机代理
# 注意：只匹配游戏 uid，否则代理/机器人自己的流量也会被重定向（自循环）
set -e
GAME_UID="${1:-10236}"     # com.netease.x19 的 uid；用 stat -c %u /proc/$(pidof com.netease.x19)/stat 获取
IP=$(ip -4 -o addr show scope global 2>/dev/null | awk '{print $4}' | cut -d/ -f1 | head -1)
echo "game uid=$GAME_UID local ip=$IP"

# 清理旧规则（可重复执行）
for i in 1 2 3 4 5; do
  iptables -t nat -D OUTPUT -p udp --dport 18073 -m owner --uid-owner "$GAME_UID" -j DNAT --to-destination "$IP:19132" 2>/dev/null || true
done

# 新增规则
iptables -t nat -I OUTPUT 1 -p udp --dport 18073 -m owner --uid-owner "$GAME_UID" -j DNAT --to-destination "$IP:19132"
iptables -t nat -L OUTPUT -v -n | head -5

echo "提示："
echo "  * 规则只对「新建的 UDP conntrack 流」生效；旧连接会绕过，需强制停止游戏后重进"
echo "  * 查看旧连接：cat /proc/net/nf_conntrack | grep 18073"
echo "  * 清理规则：重复执行本脚本前的手动 -D，或 iptables -t nat -D OUTPUT <序号>"
