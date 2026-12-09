#!/usr/bin/env python3
"""解码网易私有通道（Bedrock 包 ID=200）的 PyRpc/ModEvent 帧。

输入是 nc 的 NC_DUMP 文本格式：
    方向(c2s/s2c) 包ID 长度 十六进制载荷

帧格式：varint 长度前缀 + MessagePack 数据；前缀长度在不同消息里可能不同，
本脚本会尝试 0~5 字节的前缀，取第一个能完整解出 MessagePack 对象的偏移。

用法：
    python3 pyrpc_decode.py join.dump                 # 解所有 id=200
    python3 pyrpc_decode.py join.dump --id 203 --id 236
    python3 pyrpc_decode.py join.dump --raw           # 同时打印原始十六进制
"""
import argparse, sys
try:
    import msgpack
except ImportError:
    sys.exit('需要 pip install msgpack')

def varint(b, i=0):
    v = s = 0
    while i < len(b):
        x = b[i]; i += 1
        v |= (x & 0x7f) << s
        s += 7
        if not x & 0x80:
            return v, i
    return 0, i

def decode(body: bytes):
    for off in range(0, 6):
        try:
            u = msgpack.Unpacker(raw=False, strict_map_key=False)
            u.feed(body[off:])
            obj = next(u)
            return off, obj
        except Exception:
            continue
    return None, None

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('dump')
    ap.add_argument('--id', type=int, action='append', default=[])
    ap.add_argument('--raw', action='store_true')
    ap.add_argument('--limit', type=int, default=0)
    args = ap.parse_args()
    ids = set(args.id or [200])

    n = 0
    for line in open(args.dump, errors='ignore'):
        parts = line.split()
        if len(parts) < 4:
            continue
        direction, pid, length, hexs = parts[0], int(parts[1]), int(parts[2]), parts[3]
        if pid not in ids:
            continue
        body = bytes.fromhex(hexs)
        off, obj = decode(body)
        n += 1
        name = obj[0] if isinstance(obj, (list, tuple)) and obj else obj
        if isinstance(name, bytes):
            name = name.decode('utf-8', 'replace')
        print(f'--- {n} {direction} id={pid} len={len(body)} prefix={off} name={name!r}')
        print('   ', repr(obj)[:500])
        if args.raw and off is not None:
            print('    hex:', body[:96].hex())
        if args.limit and n >= args.limit:
            break
    print(f'decoded {n} frames')

if __name__ == '__main__':
    main()
