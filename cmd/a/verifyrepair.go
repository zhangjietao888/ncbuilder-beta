package main

// pendingTiles 仅保留给标准导入（内部实现名 load1）的旧断点补导分片逻辑读取。
// 自动导出检查、自动比对和自动补导的实现已删除；普通 load 永不设置它，
// 导入完成后只发送方块/NBT 并返回，不调用 export。
var pendingTiles map[int]bool
