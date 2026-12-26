<#
.SYNOPSIS
    PhoneManager v2 一键发版与 Tag 推送脚本（Windows PowerShell 5.1+）
    推送 v* Annotated Tag 后自动触发 GitHub Actions 全平台全架构发版流水线：
      - 7 架构内嵌前端一体化服务端单二进制（Linux amd64/arm64/armv7、Windows amd64/arm64、macOS amd64/arm64）
      - 独立管理后台静态部署包（phonemanager-web-vX.Y.Z.tar.gz）
      - 3 架构 GHCR 容器镜像（linux/amd64、linux/arm64、linux/arm/v7）
      - 固定签名 R8 通用 Android Agent APK（~298 KB，0 .so）+ SIGNATURE_CHECKSUM + SHA256SUMS.txt

.EXAMPLE
    .\scripts\release.ps1                          # 交互式引导发版（展示最新 Tag 与未发版提交清单）
    .\scripts\release.ps1 -Bump patch              # 免交互补丁递增发版（如 v2.1.0 -> v2.1.1）
    .\scripts\release.ps1 -Bump minor              # 免交互次版本递增发版（如 v2.1.0 -> v2.2.0）
    .\scripts\release.ps1 -Bump major              # 免交互主版本递增发版（如 v2.1.0 -> v3.0.0）
    .\scripts\release.ps1 -Bump beta               # 免交互 Beta 预发布发版（如 v2.1.0 -> v2.1.1-beta.1）
    .\scripts\release.ps1 -Version v2.1.0          # 指定版本号发版（支持 vX.Y.Z 或 vX.Y.Z-beta.N）
    .\scripts\release.ps1 -PushOnly                # 仅推送当前分支，不创建 Tag
    .\scripts\release.ps1 -Bump patch -DryRun      # 演练模式：仅展示将执行的命令，不改动 Git
    .\scripts\release.ps1 -Version v2.1.0 -NoPush  # 仅在本地创建 Annotated Tag，不推送远端
#>
[CmdletBinding()]
param(
    [ValidateSet('', 'patch', 'minor', 'major', 'beta')]
    [string]$Bump = '',

    [ValidatePattern('^$|^v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$')]
    [string]$Version = '',

    [string]$Remote = 'origin',

    [string]$Notes = '',

    [switch]$PushOnly,
    [switch]$AllowDirty,
    [switch]$DryRun,
    [switch]$NoPush
)

$ErrorActionPreference = 'Stop'

try {
    [Console]::OutputEncoding = [System.Text.Encoding]::UTF8
    $OutputEncoding = [System.Text.Encoding]::UTF8
} catch {}

if ($PushOnly -and ($Bump -ne '' -or $Version -ne '')) {
    throw '-PushOnly 不能与 -Bump 或 -Version 同时使用。'
}
if ($Bump -ne '' -and $Version -ne '') {
    throw '-Bump 与 -Version 不能同时指定，请二选一。'
}

$RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
Push-Location $RepoRoot

function Invoke-GitChecked {
    param(
        [string]$Desc,
        [string[]]$GitArgs
    )
    & git @GitArgs
    if ($LASTEXITCODE -ne 0) {
        throw "$Desc 失败（git $($GitArgs -join ' ')，exit=$LASTEXITCODE）"
    }
}

try {
    Write-Host ''
    Write-Host '============================================================' -ForegroundColor Cyan
    Write-Host '  PhoneManager v2 一键全平台发版工具 (Release & Tag)' -ForegroundColor Cyan
    Write-Host '============================================================' -ForegroundColor Cyan

    $branch = (git rev-parse --abbrev-ref HEAD).Trim()
    if ($LASTEXITCODE -ne 0 -or $branch -eq 'HEAD') {
        throw '当前处于 detached HEAD 或非 Git 仓库状态，无法推送分支。'
    }

    $remoteUrl = ''
    try {
        $remoteUrl = (git remote get-url $Remote 2>$null).Trim()
    } catch {}
    if ([string]::IsNullOrWhiteSpace($remoteUrl)) {
        $remoteUrl = 'https://github.com/PikachuCN/PhoneManagerV2'
    }
    $repoWebUrl = $remoteUrl -replace '\.git$', ''
    if ($repoWebUrl -match '^git@github\.com:(.+)$') {
        $repoWebUrl = "https://github.com/$($Matches[1])"
    }

    # 1. 工作区洁净度校验
    $dirty = @(git status --porcelain)
    if ($dirty.Count -gt 0 -and -not $AllowDirty) {
        Write-Host '[警告] 检测到工作区存在未提交改动：' -ForegroundColor Red
        $dirty | Select-Object -First 15 | ForEach-Object { Write-Host "  $_" -ForegroundColor Yellow }
        if ($dirty.Count -gt 15) {
            Write-Host ("  ... 共 {0} 处未提交变更" -f $dirty.Count) -ForegroundColor DarkGray
        }
        throw '发版前请先提交或暂存本地改动（若确需忽略请显式传入 -AllowDirty）。'
    }

    # 2. 同步远端 Tag
    Write-Host ''
    Write-Host ("-> 正在从 {0} 同步远端 Tag ..." -f $Remote) -ForegroundColor DarkGray
    & git fetch $Remote --tags --quiet 2>$null
    if ($LASTEXITCODE -ne 0) {
        Write-Host '[提示] 无法连接远端同步 Tag（可能离线），将基于本地已有 Tag 推算版本。' -ForegroundColor Yellow
    }

    $allTags = @(git tag --list 'v*' --sort=-v:refname | Where-Object { $_ -and $_.Trim() -ne '' })
    $latestTag = if ($allTags.Count -gt 0) { $allTags[0].Trim() } else { '' }
    $latestStableTag = ($allTags | Where-Object { $_ -match '^v\d+\.\d+\.\d+$' } | Select-Object -First 1)
    $tagsAtHead = @(git tag --points-at HEAD | Where-Object { $_ -and $_.Trim() -ne '' })
    $headSha = (git rev-parse --short HEAD).Trim()

    if ($latestTag) {
        $commitsSince = [int](git rev-list "$latestTag..HEAD" --count)
    } else {
        $commitsSince = [int](git rev-list HEAD --count)
    }

    Write-Host ''
    Write-Host '------------------------ 当前仓库状态 ------------------------' -ForegroundColor Cyan
    Write-Host ("  当前分支      : {0} ({1})" -f $branch, $headSha)
    Write-Host ("  远端仓库      : {0}" -f $repoWebUrl)
    Write-Host ("  最新 Tag      : {0}" -f $(if ($latestTag) { $latestTag } else { '(尚无历史版本 Tag)' }))
    Write-Host ("  未发版提交数  : {0} 条" -f $commitsSince)
    if ($tagsAtHead.Count -gt 0) {
        Write-Host ("  HEAD 已有 Tag : {0}" -f ($tagsAtHead -join ', ')) -ForegroundColor Yellow
    }
    if ($dirty.Count -gt 0) {
        Write-Host ("  工作区状态    : 存在 {0} 处未提交改动（已启用 -AllowDirty，仅推送已提交历史）" -f $dirty.Count) -ForegroundColor Yellow
    } else {
        Write-Host '  工作区状态    : 洁净 (clean)' -ForegroundColor Green
    }

    Write-Host ''
    if ($latestTag) {
        Write-Host ("-------------------- 自 {0} 以来的提交 --------------------" -f $latestTag) -ForegroundColor Cyan
        if ($commitsSince -gt 0) {
            git -c core.quotepath=false -c i18n.logOutputEncoding=utf-8 log "$latestTag..HEAD" --oneline --no-decorate -n 15 | ForEach-Object { Write-Host "  $_" }
            if ($commitsSince -gt 15) { Write-Host ("  ... 共 {0} 条提交" -f $commitsSince) -ForegroundColor DarkGray }
        } else {
            Write-Host '  (无新增提交)' -ForegroundColor DarkGray
        }
    } else {
        Write-Host '-------------------- 最近中文里程碑提交 --------------------' -ForegroundColor Cyan
        git -c core.quotepath=false -c i18n.logOutputEncoding=utf-8 log --oneline --no-decorate -n 12 | ForEach-Object { Write-Host "  $_" }
    }

    # 3. 计算候选语义版本号（若无历史 Tag，智能建议 v2.1.0 / v2.1.0-beta.1）
    $nextPatch = 'v2.1.0'
    $nextMinor = 'v2.2.0'
    $nextMajor = 'v3.0.0'
    $nextBeta  = 'v2.1.0-beta.1'

    if ($latestTag) {
        $baseMaj = 2; $baseMin = 1; $basePat = 0
        if ($latestStableTag -and $latestStableTag -match '^v(\d+)\.(\d+)\.(\d+)$') {
            $baseMaj = [int]$Matches[1]; $baseMin = [int]$Matches[2]; $basePat = [int]$Matches[3]
            $nextPatch = "v$baseMaj.$baseMin.$($basePat + 1)"
            $nextMinor = "v$baseMaj.$($baseMin + 1).0"
            $nextMajor = "v$($baseMaj + 1).0.0"
        } elseif ($latestTag -match '^v(\d+)\.(\d+)\.(\d+)') {
            $baseMaj = [int]$Matches[1]; $baseMin = [int]$Matches[2]; $basePat = [int]$Matches[3]
            $nextPatch = "v$baseMaj.$baseMin.$basePat"
            $nextMinor = "v$baseMaj.$($baseMin + 1).0"
            $nextMajor = "v$($baseMaj + 1).0.0"
        }

        if ($latestTag -match '^v(\d+)\.(\d+)\.(\d+)-beta\.(\d+)$') {
            $bm = [int]$Matches[1]; $bn = [int]$Matches[2]; $bp = [int]$Matches[3]; $bb = [int]$Matches[4]
            $nextBeta = "v$bm.$bn.$bp-beta.$($bb + 1)"
        } else {
            $nextBeta = "$nextPatch-beta.1"
        }
    }

    # 4. 决定目标发版 Tag
    $newTag = ''
    $isInteractive = (-not $PushOnly) -and ($Bump -eq '') -and ($Version -eq '')

    if ($PushOnly) {
        $newTag = ''
    } elseif ($Version -ne '') {
        $newTag = $Version.Trim()
    } elseif ($Bump -ne '') {
        $newTag = switch ($Bump) {
            'patch' { $nextPatch }
            'minor' { $nextMinor }
            'major' { $nextMajor }
            'beta'  { $nextBeta }
        }
    } else {
        Write-Host ''
        Write-Host '请选择发版方式：' -ForegroundColor Cyan
        Write-Host ("  [1] patch 正式补丁版  -> {0}" -f $nextPatch)
        Write-Host ("  [2] minor 正式次版本  -> {0}" -f $nextMinor)
        Write-Host ("  [3] major 正式主版本  -> {0}" -f $nextMajor)
        Write-Host ("  [4] beta  灰度预发布  -> {0}" -f $nextBeta)
        Write-Host  '  [5] 自定义版本号 (例如 v2.1.0 或 v2.2.0-rc.1)'
        Write-Host  '  [0] 仅推送分支，不创建 Tag（默认）'
        $choice = Read-Host '请输入选项编号 [0-5]'
        switch ($choice.Trim()) {
            '1' { $newTag = $nextPatch }
            '2' { $newTag = $nextMinor }
            '3' { $newTag = $nextMajor }
            '4' { $newTag = $nextBeta }
            '5' {
                while ($true) {
                    $custom = (Read-Host '请输入自定义版本号（格式 vX.Y.Z 或 vX.Y.Z-beta.1，留空取消）').Trim()
                    if ([string]::IsNullOrWhiteSpace($custom)) { break }
                    if ($custom -match '^v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$') {
                        $newTag = $custom
                        break
                    }
                    Write-Host '  格式无效，请以 v 开头并符合语义化版本（如 v2.1.0 或 v2.1.0-beta.1）' -ForegroundColor Yellow
                }
            }
            default { $newTag = '' }
        }
    }

    if ($newTag -ne '') {
        & git rev-parse -q --verify "refs/tags/$newTag" 2>$null | Out-Null
        if ($LASTEXITCODE -eq 0) {
            throw "Tag '$newTag' 已存在，请更换新的版本号。"
        }
        if ($latestTag -and $commitsSince -eq 0) {
            Write-Host ("[提示] 当前 HEAD 相对 {0} 无新增提交，新 Tag {1} 将指向同一提交。" -f $latestTag, $newTag) -ForegroundColor Yellow
        }
    }

    # 5. 待执行摘要与预期多架构产物说明
    $tagMessage = if ([string]::IsNullOrWhiteSpace($Notes)) { "发布版本 $newTag" } else { "发布版本 $newTag - $Notes" }

    Write-Host ''
    Write-Host '------------------------ 待执行操作 ------------------------' -ForegroundColor Cyan
    if (-not $NoPush) {
        Write-Host ("  1. git push -u {0} {1}" -f $Remote, $branch)
    } else {
        Write-Host '  1. (已指定 -NoPush，跳过分支推送)' -ForegroundColor DarkYellow
    }
    if ($newTag -ne '') {
        Write-Host ("  2. git tag -a {0} -m `"{1}`"" -f $newTag, $tagMessage)
        if (-not $NoPush) {
            Write-Host ("  3. git push {0} {1}" -f $Remote, $newTag)
        } else {
            Write-Host '  3. (已指定 -NoPush，跳过 Tag 推送)' -ForegroundColor DarkYellow
        }
        Write-Host ''
        Write-Host ("  推送 {0} 后 GitHub Actions 将自动产出以下全平台资产：" -f $newTag) -ForegroundColor Yellow
        Write-Host '    • 7 架构单文件一体化服务端 : linux(amd64/arm64/armv7) · windows(amd64/arm64) · darwin(amd64/arm64)'
        Write-Host ("    • 独立管理后台静态部署包   : phonemanager-web-{0}.tar.gz" -f $newTag)
        Write-Host '    • 3 架构 GHCR 容器镜像     : linux/amd64 · linux/arm64 · linux/arm/v7'
        Write-Host ("    • 签名 R8 Android Agent    : PhoneManager-Agent-{0}-release.apk + SIGNATURE_CHECKSUM + SHA256SUMS.txt" -f $newTag)
    }

    if ($DryRun) {
        Write-Host ''
        Write-Host '[DryRun] 演练完成，未修改任何本地 Tag 或执行远端推送。' -ForegroundColor Green
        exit 0
    }

    if ($isInteractive) {
        $confirm = Read-Host '确认执行上述发版操作？(y/N)'
        if ($confirm -notmatch '^[yY]$') {
            Write-Host '已取消发版操作。' -ForegroundColor Yellow
            exit 0
        }
    }

    # 6. 正式执行
    if (-not $NoPush) {
        Write-Host ''
        Write-Host ("-> 正在推送分支 {0} 到 {1} ..." -f $branch, $Remote) -ForegroundColor Magenta
        Invoke-GitChecked '推送分支' @('push', '-u', $Remote, $branch)
    }

    if ($newTag -ne '') {
        Write-Host ("-> 正在创建 Annotated Tag {0} ..." -f $newTag) -ForegroundColor Magenta
        $msgFile = Join-Path $env:TEMP "pm-tag-msg-$(Get-Random).txt"
        $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
        [System.IO.File]::WriteAllText($msgFile, $tagMessage + "`n", $utf8NoBom)
        try {
            Invoke-GitChecked '创建 Tag' @('-c', 'i18n.commitEncoding=utf-8', 'tag', '-a', $newTag, '-F', $msgFile)
        } finally {
            if (Test-Path $msgFile) { Remove-Item -Path $msgFile -Force }
        }

        if (-not $NoPush) {
            Write-Host ("-> 正在推送 Tag {0} 到 {1} ..." -f $newTag, $Remote) -ForegroundColor Magenta
            & git push $Remote $newTag
            if ($LASTEXITCODE -ne 0) {
                throw "推送 Tag $newTag 失败！本地 Tag 已创建，可重试 git push $Remote $newTag 或执行 git tag -d $newTag 撤销。"
            }
        }
    }

    Write-Host ''
    Write-Host '============================================================' -ForegroundColor Green
    Write-Host '[成功] PhoneManager v2 发版推送已完成！' -ForegroundColor Green
    Write-Host '============================================================' -ForegroundColor Green
    if (-not $NoPush) {
        Write-Host ("  分支推送 : {0} -> {1}" -f $branch, $Remote)
    }
    if ($newTag -ne '') {
        Write-Host ("  版本标签 : {0}" -f $newTag)
        Write-Host ("  Actions  : {0}/actions" -f $repoWebUrl) -ForegroundColor Cyan
        Write-Host ("  Releases : {0}/releases/tag/{1}" -f $repoWebUrl, $newTag) -ForegroundColor Cyan
    }
    Write-Host ''
}
finally {
    Pop-Location
}
