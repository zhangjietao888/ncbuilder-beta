#Requires -Version 5.1
<#
.SYNOPSIS
  发布前审计：本地源码目录和 GitHub 仓库是否一致。

.DESCRIPTION
  背景：手工列清单推送会漏文件。上一次发正式版就漏了 35 个源文件、
  22 个内容过时的文件和 12 MB 的 go:embed 资源，仓库 clone 下来编译不过。
  这个脚本把「本地有 / 仓库有」做全量对比，发布前跑一遍。

  它只读 GitHub，不改任何东西；加 -Fix 才会把「缺失」和「大小不一致」
  的文件补推上去（绝不删除仓库里多出来的文件，那些会单独列出来让人看）。

.PARAMETER Local
  本地源码目录。默认是脚本所在目录的上一级。

.PARAMETER Repo
  owner/name。不传就自动读本地 install.sh 里的 REPO="..."。

.PARAMETER Branch
  分支，默认 main。

.PARAMETER Token
  GitHub token。默认读环境变量 GITHUB_TOKEN。
  公开仓库不带 token 也能读（每小时 60 次，够用）；-Fix 必须有写权限的 token。

.PARAMETER Fix
  把「仓库缺失」和「内容不一致」的文件补推上去（一个 commit）。

.PARAMETER ShowExcluded
  列出被排除规则跳过的本地文件（构建产物、临时文件、旧备份等）。

.EXAMPLE
  pwsh -File tools\audit-repo.ps1
  pwsh -File tools\audit-repo.ps1 -Repo zhangjietao888/ncbuilder-beta -Token $env:GITHUB_TOKEN
  pwsh -File tools/audit-repo.ps1 -Fix

.NOTES
  退出码：0 一致；1 有差异；2 出错。
#>
param(
    [string]$Local = '',
    [string]$Repo = '',
    [string]$Branch = 'main',
    [string]$Token = $env:GITHUB_TOKEN,
    [switch]$Fix,
    [switch]$ShowExcluded
)

$ErrorActionPreference = 'Stop'
try { [Console]::OutputEncoding = [System.Text.Encoding]::UTF8 } catch {}

function Fail([string]$m) {
    Write-Host ('  错误：' + $m) -ForegroundColor Red
    exit 2
}

# ---------- 定位本地目录和仓库 ----------
if (-not $Local) { $Local = Split-Path -Parent $PSScriptRoot }
if (-not (Test-Path -LiteralPath $Local)) { Fail ('本地目录不存在：' + $Local) }
$Local = (Resolve-Path -LiteralPath $Local).Path.TrimEnd('\')

if (-not $Repo) {
    $inst = Join-Path $Local 'install.sh'
    if (Test-Path -LiteralPath $inst) {
        $t = [System.IO.File]::ReadAllText($inst, [System.Text.Encoding]::UTF8)
        $m = [regex]::Match($t, 'REPO="([^"]+)"')
        if ($m.Success) { $Repo = $m.Groups[1].Value }
    }
}
if (-not $Repo) { Fail '没法确定仓库名：用 -Repo owner/name 指定，或确认 install.sh 里有 REPO="..."' }
$repoName = ($Repo -split '/')[-1]
$isBeta = $repoName -like '*-beta'

if (-not $Token) { $Token = $env:GITHUB_TOKEN }
$api = 'https://api.github.com'
$headers = @{ Accept = 'application/vnd.github+json'; 'User-Agent' = 'nc-repo-audit' }
if ($Token) { $headers['Authorization'] = 'token ' + $Token }

# ---------- 排除规则 ----------
# 这些不是仓库源码：构建产物、运行时抓取、备份、临时脚本。
# 仓库里如果出现它们（历史残留），也不参与「仓库多出」的统计。
function Test-Excluded([string]$rel) {
    if ($rel -match '^(\.git|\.probe|\.idea|node_modules)/') { return $true }
    if ($rel -match '(^|/)__pycache__/') { return $true }
    if ($rel -match '(^|/)_.*') { return $true }                 # _ 开头的临时文件/目录
    if ($rel -match '\.(exe|log|tmp|swp|pyc|orig)$') { return $true }
    if ($rel -match '\.(new|bak)$') { return $true }             # 生成物副本、备份
    if ($rel -match '\.brotli\.1\.19bak$') { return $true }      # 旧映射表备份
    if ($rel -match '(^|/)\.DS_Store$') { return $true }
    # 两个仓库各自的 changelog，名字不同
    if ($rel -eq 'CHANGELOG-Beta.md' -and -not $isBeta) { return $true }
    if ($rel -eq 'CHANGELOG.md' -and $isBeta) { return $true }
    # cmd/a/核镇.schem 是 testdata 里那份的副本，不单独提交
    if ($rel -eq 'cmd/a/核镇.schem') { return $true }
    return $false
}

function Get-RemoteTree {
    $uri = "$api/repos/$Repo/git/trees/" + [uri]::EscapeDataString($Branch) + '?recursive=1'
    try {
        $r = Invoke-RestMethod -Uri $uri -Headers $headers -TimeoutSec 120
    } catch {
        Fail ('读仓库失败：' + $_.Exception.Message)
    }
    if ($r.truncated) { Write-Host '  ⚠ GitHub 返回的树被截断（仓库文件过多），结果可能不全' -ForegroundColor Yellow }
    $map = @{}
    foreach ($t in $r.tree) {
        if ($t.type -eq 'blob') {
            $map[$t.path] = [pscustomobject]@{ Size = [int64]$t.size; Sha = [string]$t.sha }
        }
    }
    return $map
}

# 本地文件的 Git blob SHA1（和 GitHub tree 返回的 sha 同一套算法）：
#   sha1("blob " + 字节数 + NUL + 文件内容)
# 比大小更严格：等长的改动也能比出来。
function Get-GitBlobSha([string]$path) {
    $bytes = [System.IO.File]::ReadAllBytes($path)
    $header = [System.Text.Encoding]::ASCII.GetBytes('blob ' + $bytes.Length + [char]0)
    $sha = [System.Security.Cryptography.SHA1]::Create()
    try {
        [void]$sha.TransformBlock($header, 0, $header.Length, $null, 0)
        [void]$sha.TransformFinalBlock($bytes, 0, $bytes.Length)
        return ([BitConverter]::ToString($sha.Hash) -replace '-', '').ToLower()
    } finally {
        $sha.Dispose()
    }
}

function Get-LocalTree {
    $map = @{}
    $excluded = @()
    $prefixLen = $Local.Length + 1
    $files = Get-ChildItem -LiteralPath $Local -Recurse -File -Force
    foreach ($f in $files) {
        $rel = $f.FullName.Substring($prefixLen).Replace('\', '/')
        if (Test-Excluded $rel) { $excluded += $rel; continue }
        $map[$rel] = [pscustomobject]@{ Size = [int64]$f.Length; Sha = (Get-GitBlobSha $f.FullName) }
    }
    return @{ Map = $map; Excluded = $excluded }
}

function Compare-Trees($localMap, $repoMap) {
    $missing = @()
    $diff = @()
    $extra = @()
    foreach ($k in ($localMap.Keys | Sort-Object)) {
        $loc = $localMap[$k]
        if (-not $repoMap.ContainsKey($k)) {
            $missing += [pscustomobject]@{ Path = $k; Local = [int64]$loc.Size }
        } elseif ($repoMap[$k].Size -ne $loc.Size -or $repoMap[$k].Sha -ne $loc.Sha) {
            $sameSize = ($repoMap[$k].Size -eq $loc.Size)
            $diff += [pscustomobject]@{ Path = $k; Repo = [int64]$repoMap[$k].Size; Local = [int64]$loc.Size; SameSize = $sameSize }
        }
    }
    foreach ($k in ($repoMap.Keys | Sort-Object)) {
        if (-not $localMap.ContainsKey($k) -and -not (Test-Excluded $k)) {
            $extra += [pscustomobject]@{ Path = $k; Repo = [int64]$repoMap[$k].Size }
        }
    }
    return @{ Missing = $missing; Diff = $diff; Extra = $extra }
}

# ---------- 收集并比较 ----------
$localInfo = Get-LocalTree
$localMap = $localInfo.Map
$excluded = $localInfo.Excluded
$repoMap = Get-RemoteTree
$cmp = Compare-Trees $localMap $repoMap

Write-Host ''
Write-Host '=== 一致性审计 ===' -ForegroundColor Cyan
Write-Host ('  本地  ' + $Local)
Write-Host ('  仓库  ' + $Repo + ' @ ' + $Branch)
Write-Host ('  本地文件 ' + $localMap.Count + ' 个（排除 ' + $excluded.Count + ' 个），仓库文件 ' + $repoMap.Count + ' 个')
Write-Host ''

function Show-Report($cmp) {
    if ($cmp.Missing.Count -eq 0 -and $cmp.Diff.Count -eq 0 -and $cmp.Extra.Count -eq 0) {
        Write-Host '  ✓ 全部一致' -ForegroundColor Green
        return
    }
    Write-Host ('  ⚠ 有差异：仓库缺失 ' + $cmp.Missing.Count + ' / 内容不一致 ' + $cmp.Diff.Count + ' / 仓库多出 ' + $cmp.Extra.Count) -ForegroundColor Yellow
    Write-Host ''
    if ($cmp.Missing.Count -gt 0) {
        Write-Host ('  [仓库缺失] ' + $cmp.Missing.Count + ' 个（本地有，仓库没有）') -ForegroundColor Yellow
        foreach ($m in $cmp.Missing) {
            Write-Host ('    ' + $m.Path.PadRight(58) + ($m.Local.ToString().PadLeft(9)) + ' 字节')
        }
        Write-Host ''
    }
    if ($cmp.Diff.Count -gt 0) {
        Write-Host ('  [内容不一致] ' + $cmp.Diff.Count + ' 个（大小或 Git blob SHA 不同）') -ForegroundColor Yellow
        foreach ($d in $cmp.Diff) {
            $note = ''
            if ($d.SameSize) { $note = '  (等长，内容不同)' }
            Write-Host ('    ' + $d.Path.PadRight(58) + '仓库 ' + $d.Repo.ToString().PadLeft(9) + ' / 本地 ' + $d.Local.ToString().PadLeft(9) + $note)
        }
        Write-Host ''
    }
    if ($cmp.Extra.Count -gt 0) {
        Write-Host ('  [仓库多出] ' + $cmp.Extra.Count + ' 个（仓库有，本地没有 —— 不会自动删除）') -ForegroundColor Yellow
        foreach ($e in $cmp.Extra) {
            Write-Host ('    ' + $e.Path.PadRight(58) + ($e.Repo.ToString().PadLeft(9)) + ' 字节')
        }
        Write-Host ''
    }
}

Show-Report $cmp

if ($ShowExcluded) {
    Write-Host ('  [已排除] ' + $excluded.Count + ' 个') -ForegroundColor DarkGray
    foreach ($x in ($excluded | Sort-Object)) { Write-Host ('    ' + $x) -ForegroundColor DarkGray }
    Write-Host ''
}

# ---------- -Fix：只补缺失和内容不一致，不删仓库多出的 ----------
if ($Fix) {
    $todo = @()
    foreach ($m in $cmp.Missing) { $todo += $m.Path }
    foreach ($d in $cmp.Diff) { $todo += $d.Path }
    if ($todo.Count -eq 0) {
        Write-Host '  没有需要推送的文件' -ForegroundColor Green
    } else {
        if (-not $Token) { Fail '-Fix 需要写权限的 token（-Token 或环境变量 GITHUB_TOKEN）' }
        Write-Host ('=== 推送 ' + $todo.Count + ' 个文件 ===') -ForegroundColor Cyan
        try {
            $ref = Invoke-RestMethod -Uri "$api/repos/$Repo/git/ref/heads/$Branch" -Headers $headers -TimeoutSec 60
            $head = $ref.object.sha
            $entries = @()
            foreach ($rel in $todo) {
                $full = Join-Path $Local ($rel.Replace('/', '\'))
                $bytes = [System.IO.File]::ReadAllBytes($full)
                $b64 = [Convert]::ToBase64String($bytes)
                $body = '{"content":"' + $b64 + '","encoding":"base64"}'
                $blob = Invoke-RestMethod -Uri "$api/repos/$Repo/git/blobs" -Method Post -Headers $headers -TimeoutSec 300 `
                    -Body ([System.Text.Encoding]::UTF8.GetBytes($body)) -ContentType 'application/json'
                $entries += @{ path = $rel; mode = '100644'; type = 'blob'; sha = $blob.sha }
                Write-Host ('  上传 ' + $rel)
            }
            $treeBody = @{ base_tree = $head; tree = $entries } | ConvertTo-Json -Depth 6 -Compress
            $newTree = Invoke-RestMethod -Uri "$api/repos/$Repo/git/trees" -Method Post -Headers $headers -TimeoutSec 300 `
                -Body ([System.Text.Encoding]::UTF8.GetBytes($treeBody)) -ContentType 'application/json'
            $msg = 'chore: 同步本地源码（' + $todo.Count + ' 个文件）' + "`n`n" + '由 tools/audit-repo.ps1 -Fix 生成'
            $commitBody = @{ message = $msg; tree = $newTree.sha; parents = @($head) } | ConvertTo-Json -Depth 6 -Compress
            $commit = Invoke-RestMethod -Uri "$api/repos/$Repo/git/commits" -Method Post -Headers $headers -TimeoutSec 300 `
                -Body ([System.Text.Encoding]::UTF8.GetBytes($commitBody)) -ContentType 'application/json'
            $refBody = @{ sha = $commit.sha; force = $false } | ConvertTo-Json -Compress
            Invoke-RestMethod -Uri "$api/repos/$Repo/git/refs/heads/$Branch" -Method Patch -Headers $headers -TimeoutSec 120 `
                -Body ([System.Text.Encoding]::UTF8.GetBytes($refBody)) -ContentType 'application/json' | Out-Null
            Write-Host ('  ✓ 已提交 ' + $commit.sha.Substring(0, 8) + '（' + $todo.Count + ' 个文件）') -ForegroundColor Green

            # 重新比对一次
            $repoMap = Get-RemoteTree
            $cmp = Compare-Trees $localMap $repoMap
            Write-Host ''
            Write-Host '=== 推送后复核 ===' -ForegroundColor Cyan
            Show-Report $cmp
        } catch {
            Fail ('推送失败：' + $_.Exception.Message)
        }
    }
}

if ($cmp.Missing.Count -gt 0 -or $cmp.Diff.Count -gt 0 -or $cmp.Extra.Count -gt 0) { exit 1 }
exit 0
