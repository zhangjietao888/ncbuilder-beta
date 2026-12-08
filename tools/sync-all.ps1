# 三端同步构建 + 发布
#
# 用法（改完代码之后跑这一条）：
#   pwsh -File tools\sync-all.ps1
#   pwsh -File tools\sync-all.ps1 -Upload        # 顺便推到 GitHub release
#
# 它做五件事：
#   1. 跑测试（不过就停）
#   2. 编译三端：windows/amd64、linux/amd64、linux/arm64
#   3. 打 Linux 的 tar.gz（含 README + LICENSE）
#   4. 同步到 Desktop\nc\nc.exe（本地跑的那份）
#   5. 打印三端的 sha256，方便核对是否同一份代码
#
# 为什么必须三端一起：改一处逻辑，三个平台的二进制都会变。
# 只更新其中一个，另外两个就是旧代码 —— 用户下到哪个平台都可能踩旧 bug。

param(
    [switch]$Upload,
    [string]$Token = $env:GITHUB_TOKEN
)

$ErrorActionPreference = 'Stop'
$src = Split-Path -Parent $PSScriptRoot
if (-not (Test-Path (Join-Path $src 'go.mod'))) {
    Write-Host '  找不到 go.mod，请在仓库根目录下运行' -ForegroundColor Red
    exit 1
}
$dist = Join-Path (Split-Path -Parent $src) 'ncbuilder-dist'
if (-not (Test-Path $dist)) { New-Item -ItemType Directory -Path $dist -Force | Out-Null }

Write-Host '=== 1. 测试 ===' -ForegroundColor Cyan
Push-Location $src
$env:GOFLAGS = '-mod=mod'
& go test ./... 2>&1 | Select-String -Pattern '^(ok|FAIL)' | ForEach-Object { '  ' + $_.Line }
if ($LASTEXITCODE -ne 0) {
    Pop-Location
    Write-Host '  测试没过，停止' -ForegroundColor Red
    exit 1
}
Pop-Location

Write-Host ''
Write-Host '=== 2. 编译三端 ===' -ForegroundColor Cyan
$targets = @(
    @{ os = 'windows'; arch = 'amd64'; name = 'nc-windows-amd64.exe' },
    @{ os = 'linux';   arch = 'amd64'; name = 'nc-linux-amd64' },
    @{ os = 'linux';   arch = 'arm64'; name = 'nc-linux-arm64' }
)
$built = @()
foreach ($t in $targets) {
    $env:GOOS = $t.os
    $env:GOARCH = $t.arch
    $env:CGO_ENABLED = '0'
    $outFile = Join-Path $dist $t.name
    Push-Location $src
    & go build -trimpath -ldflags '-s -w' -o $outFile ./cmd/a 2>&1 | Select-Object -First 3 | ForEach-Object { '    ' + $_ }
    $code = $LASTEXITCODE
    Pop-Location
    if ($code -ne 0) {
        Remove-Item Env:\GOOS, Env:\GOARCH, Env:\CGO_ENABLED -ErrorAction SilentlyContinue
        Write-Host ('  ' + $t.name + ' 编译失败') -ForegroundColor Red
        exit 1
    }
    $sha = (Get-FileHash $outFile -Algorithm SHA256).Hash.Substring(0, 12)
    $sz = [math]::Round((Get-Item $outFile).Length / 1MB, 2)
    $built += [pscustomobject]@{ Name = $t.name; Size = $sz; SHA = $sha }
    Write-Host ('  ' + $t.name.PadRight(24) + $sz.ToString().PadLeft(6) + ' MB  ' + $sha)
}
Remove-Item Env:\GOOS, Env:\GOARCH, Env:\CGO_ENABLED -ErrorAction SilentlyContinue

Write-Host ''
Write-Host '=== 3. 打 tar.gz ===' -ForegroundColor Cyan
foreach ($n in @('nc-linux-amd64', 'nc-linux-arm64')) {
    $dir = Join-Path $env:TEMP ('pk-' + $n)
    if (Test-Path $dir) { Remove-Item $dir -Recurse -Force }
    New-Item -ItemType Directory -Path $dir -Force | Out-Null
    Copy-Item (Join-Path $dist $n) (Join-Path $dir 'nc') -Force
    Copy-Item (Join-Path $src 'README.md'), (Join-Path $src 'LICENSE') $dir -Force
    # 文档一起打进去：下载的人不用再去 GitHub 翻
    if (Test-Path (Join-Path $src 'docs')) {
        Copy-Item (Join-Path $src 'docs') (Join-Path $dir 'docs') -Recurse -Force
    }
    $tgz = Join-Path $dist ($n + '.tar.gz')
    if (Test-Path $tgz) { Remove-Item $tgz -Force }
    Push-Location $dir
    $items = @('nc', 'README.md', 'LICENSE')
    if (Test-Path 'docs') { $items += 'docs' }
    & tar -czf $tgz @items 2>&1 | Out-Null
    Pop-Location
    Write-Host ('  ' + $n + '.tar.gz  ' + [math]::Round((Get-Item $tgz).Length / 1MB, 2) + ' MB')
}

Write-Host ''
Write-Host '=== 4. 同步本地 ===' -ForegroundColor Cyan
# 本地那份：先更新仓库根目录的，再把用户目录下的（如果存在）也更新
$inRepo = Join-Path $src 'nc.exe'
Copy-Item (Join-Path $dist 'nc-windows-amd64.exe') $inRepo -Force
Write-Host ('  ' + $inRepo + ' 已更新')
$sibling = Join-Path (Split-Path -Parent $src) 'nc\nc.exe'
if (Test-Path (Split-Path -Parent $sibling)) {
    Copy-Item (Join-Path $dist 'nc-windows-amd64.exe') $sibling -Force
    Write-Host ('  ' + $sibling + ' 已更新')
}

Write-Host ''
Write-Host '=== 5. 三端核对 ===' -ForegroundColor Cyan
$built | ForEach-Object { Write-Host ('  ' + $_.Name.PadRight(24) + $_.SHA) }
Write-Host '  （三个 SHA 不同是正常的：不同架构编出来的字节当然不一样。"同一份代码"看的是编译时间戳和本次运行。）'

if ($Upload) {
    Write-Host ''
    Write-Host '=== 6. 上传 release ===' -ForegroundColor Cyan
    if (-not $Token) {
        Write-Host '  没有 token，跳过。' -ForegroundColor Yellow
        Write-Host '  设置方式：$env:GITHUB_TOKEN = "ghp_..."，或者 -Token ghp_...'
        exit 0
    }
    $h = @{ Authorization = "token $Token"; 'User-Agent' = 'ncbuilder'; Accept = 'application/vnd.github+json' }
    $repo = 'zhangjietao888/ncbuilder'
    $rel = Invoke-RestMethod -Uri "https://api.github.com/repos/$repo/releases/tags/v1.0.0" -Headers $h -TimeoutSec 30
    foreach ($a in $rel.assets) {
        try { Invoke-RestMethod -Uri ("https://api.github.com/repos/$repo/releases/assets/" + $a.id) -Method Delete -Headers $h -TimeoutSec 30 | Out-Null } catch {}
    }
    Start-Sleep -Seconds 3
    $up = ($rel.upload_url -replace '\{.*$', '')
    $files = @(
        @{ p = (Join-Path $dist 'nc-windows-amd64.exe'); n = 'nc.exe'; t = 'application/octet-stream' },
        @{ p = (Join-Path $dist 'nc-linux-amd64.tar.gz'); n = 'nc-linux-amd64.tar.gz'; t = 'application/gzip' },
        @{ p = (Join-Path $dist 'nc-linux-arm64.tar.gz'); n = 'nc-linux-arm64.tar.gz'; t = 'application/gzip' }
    )
    foreach ($f in $files) {
        $bytes = [System.IO.File]::ReadAllBytes($f.p)
        try {
            $r = Invoke-RestMethod -Uri ($up + '?name=' + [uri]::EscapeDataString($f.n)) -Method Post -Headers $h -Body $bytes -ContentType $f.t -TimeoutSec 600
            Write-Host ('  ' + $r.name.PadRight(26) + [math]::Round($r.size / 1MB, 2) + ' MB')
        } catch {
            Write-Host ('  ' + $f.n + ' 上传失败') -ForegroundColor Red
        }
        Start-Sleep -Seconds 2
    }
}

Write-Host ''
Write-Host ''
Write-Host '=== 6. 一致性检查 ===' -ForegroundColor Cyan
$newestSrc = Get-ChildItem $src -Recurse -File |
    Where-Object { $_.Extension -in '.go', '.md' -and $_.FullName -notmatch '\.probe' } |
    Sort-Object LastWriteTime -Descending | Select-Object -First 1
$newestBin = Get-ChildItem $dist -File |
    Where-Object { $_.Name -match 'windows-amd64\.exe$|linux.*tar\.gz$' } |
    Sort-Object LastWriteTime -Descending | Select-Object -First 1
if ($newestSrc -and $newestBin) {
    Write-Host ('  源码最新  ' + $newestSrc.LastWriteTime.ToString('HH:mm:ss') + '  ' + $newestSrc.Name)
    Write-Host ('  构建最新  ' + $newestBin.LastWriteTime.ToString('HH:mm:ss') + '  ' + $newestBin.Name)
    if ($newestSrc.LastWriteTime -gt $newestBin.LastWriteTime.AddSeconds(2)) {
        Write-Host '  警告：源码比构建新，构建可能不是最新的' -ForegroundColor Yellow
    } else {
        Write-Host '  构建不旧于源码' -ForegroundColor Green
    }
}

Write-Host '完成。' -ForegroundColor Green
exit 0
$LASTEXITCODE = 0
