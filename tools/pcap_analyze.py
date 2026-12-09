#!/usr/bin/env python3
"""pcap 快速分析（不依赖 scapy）。

用法：
  python3 pcap_analyze.py cap.pcap                 # 列出所有 TCP/UDP 流
  python3 pcap_analyze.py cap.pcap --grep-marker   # 只看 0xfe/0x84 游戏流量特征
  python3 pcap_analyze.py cap.pcap --needle "文本"  # 在载荷里搜字符串（UTF-8）
  python3 pcap_analyze.py cap.pcap --dump-udp 18073 --out frames.bin  # 导出指定端口的 UDP 载荷

支持两类帧：以太网帧，以及 VPN/tun 场景下直接是 IP 头的「raw IP」帧
（手机抓包经加速器/VPN 时常见，linktype 仍写 1，用内容判断）。
"""
import argparse, struct, sys

def read_pcap(path):
    d = open(path, 'rb').read()
    magic = d[:4]
    if magic in (b'\xd4\xc3\xb2\xa1', b'\x4d\x3c\xb2\xa1'):
        endian, nano = '<', magic == b'\x4d\x3c\xb2\xa1'
    elif magic in (b'\xa1\xb2\xc3\xd4',):
        endian, nano = '>', False
    else:
        sys.exit('not classic pcap (pcapng?)')
    off, pkts = 24, []
    while off + 16 <= len(d):
        ts, frac, cap, orig = struct.unpack(endian + 'IIII', d[off:off+16]); off += 16
        fr = d[off:off+cap]; off += cap
        pkts.append((ts + (frac/1e9 if nano else frac/1e6), fr))
    return pkts

def parse(frame):
    """返回 (proto, src, sport, dst, dport, payload)。先试以太网，再试 raw IP。"""
    o = 0
    if len(frame) >= 14:
        et = struct.unpack('!H', frame[12:14])[0]
        if et in (0x0800, 0x86dd):
            return l4(frame, 14, et)
    if len(frame) > 20 and (frame[0] >> 4) == 4:
        return l4(frame, 0, 0x0800)
    if len(frame) > 40 and (frame[0] >> 4) == 6:
        return l4(frame, 0, 0x86dd)
    return None

def l4(fr, o, et):
    if et == 0x0800:
        proto = fr[o+9]
        src = '.'.join(map(str, fr[o+12:o+16])); dst = '.'.join(map(str, fr[o+16:o+20]))
        l4o = o + (fr[o] & 0xF) * 4
    else:
        proto = fr[o+6]
        src = ':'.join(f'{fr[o+8+2*i]:02x}{fr[o+9+2*i]:02x}' for i in range(8))
        dst = ':'.join(f'{fr[o+24+2*i]:02x}{fr[o+25+2*i]:02x}' for i in range(8))
        l4o = o + 40
    if proto == 6 and len(fr) >= l4o+20:
        sp, dp = struct.unpack('!HH', fr[l4o:l4o+4])
        doff = (fr[l4o+12] >> 4) * 4
        return 'TCP', src, sp, dst, dp, fr[l4o+doff:]
    if proto == 17 and len(fr) >= l4o+8:
        sp, dp = struct.unpack('!HH', fr[l4o:l4o+4])
        return 'UDP', src, sp, dst, dp, fr[l4o+8:]
    return None

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('pcap')
    ap.add_argument('--needle', action='append', default=[],
                    help='在载荷里搜 UTF-8 字符串（可多次）')
    ap.add_argument('--dump-udp', type=int, default=0, help='导出该 UDP 端口的载荷')
    ap.add_argument('--out', default='udp_frames.bin')
    args = ap.parse_args()

    pkts = read_pcap(args.pcap)
    streams, dumped = {}, 0
    needles = [(n, n.encode('utf-8')) for n in args.needle]
    for ts, fr in pkts:
        r = parse(fr)
        if not r:
            continue
        proto, src, sp, dst, dp, payload = r
        a, b = f'{src}:{sp}', f'{dst}:{dp}'
        key = tuple(sorted([a, b]))
        s = streams.setdefault(key, {'proto': proto, 'bytes': 0, 'pkts': 0})
        s['bytes'] += len(payload); s['pkts'] += 1
        for name, needle in needles:
            if needle in payload:
                print(f'[needle {name}] {a} -> {b} len={len(payload)} head={payload[:64].hex()}')
        if args.dump_udp and proto == 'UDP' and (sp == args.dump_udp or dp == args.dump_udp):
            with open(args.out, 'ab') as f:
                f.write(struct.pack('<I', len(payload))); f.write(payload)
            dumped += 1
    print(f'packets={len(pkts)} streams={len(streams)} dumped_udp={dumped}')
    for k, v in sorted(streams.items(), key=lambda x: -x[1]['bytes'])[:30]:
        print(f"{v['proto']:<3} {v['bytes']:>9}B {v['pkts']:>5}pkt  {k[0]} <-> {k[1]}")

if __name__ == '__main__':
    main()
