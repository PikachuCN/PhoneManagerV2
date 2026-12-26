<#
.SYNOPSIS
    PhoneManager v2 Android Agent 本地快捷打包脚本（支持交互记忆/传参注入服务器地址或打空地址通用包）

.DESCRIPTION
    1. 自动检测 JAVA_HOME（优先环境变量，自动回退 Android Studio JBR / Adoptium / Oracle JDK）与 Android SDK (sdk.dir)。
    2. 支持将常用测试/生产服务器地址与注册口令记忆到 android/local.properties（受 .gitignore 保护，绝不污染 Git）。
    3. 支持 -ClearServerUrl 一键打出与 GitHub Actions 一致的「空服务器地址」通用升级包。
    4. 编译 R8 压缩通用 Release APK（~290 KB，0 原生 .so），自动校验无 .so 并输出 SHA-256 与企业扫码 SIGNATURE_CHECKSUM。

.EXAMPLE
    .\scripts\build-android.ps1
    .\scripts\build-android.ps1 -ServerUrl "http://192.168.1.100:5000" -EnrollmentToken "PM-DEFAULT-ENROLL-2026"
    .\scripts\build-android.ps1 -NonInteractive -ServerUrl "https://pm.example.com" -EnrollmentToken "PM-DEFAULT-ENROLL-2026"
    .\scripts\build-android.ps1 -NonInteractive -ClearServerUrl
#>
[CmdletBinding()]
param(
    [string]$ServerUrl,
    [string]$EnrollmentToken,
    [string]$Version = "",
    [bool]$SaveToLocalProperties = $true,
    [switch]$SaveDefault,
    [switch]$NoSave,
    [switch]$ClearServerUrl,
    [switch]$NonInteractive
)

$ErrorActionPreference = "Stop"

$RootDir = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$AndroidDir = Join-Path $RootDir "android"
$LocalPropsPath = Join-Path $AndroidDir "local.properties"
$DistDir = Join-Path $RootDir "dist"

function Resolve-JavaHome {
    if (-not [string]::IsNullOrWhiteSpace($env:JAVA_HOME) -and (Test-Path (Join-Path $env:JAVA_HOME "bin\java.exe"))) {
        return $env:JAVA_HOME
    }
    $candidates = @(
        "C:\Program Files\Android\Android Studio\jbr",
        "C:\Program Files\Android\Android Studio\jre"
    )
    foreach ($base in @("C:\Program Files\Eclipse Adoptium", "C:\Program Files\Java", "C:\Program Files\Microsoft")) {
        if (Test-Path $base) {
            Get-ChildItem $base -Directory -ErrorAction SilentlyContinue | Sort-Object Name -Descending | ForEach-Object {
                $candidates += $_.FullName
            }
        }
    }
    foreach ($dir in $candidates) {
        if (Test-Path (Join-Path $dir "bin\java.exe")) {
            return $dir
        }
    }
    $javaCmd = Get-Command java -ErrorAction SilentlyContinue
    if ($javaCmd) {
        return (Split-Path -Parent (Split-Path -Parent $javaCmd.Source))
    }
    throw "未找到 JDK 17+，请安装 Android Studio 或 JDK 17 并配置 JAVA_HOME。"
}

function Resolve-AndroidSdk {
    foreach ($cand in @($env:ANDROID_HOME, $env:ANDROID_SDK_ROOT, (Join-Path $env:LOCALAPPDATA "Android\Sdk"))) {
        if (-not [string]::IsNullOrWhiteSpace($cand) -and (Test-Path $cand)) {
            return $cand
        }
    }
    return ""
}

function Read-LocalProp([string]$FilePath, [string]$Key) {
    if (-not (Test-Path $FilePath)) { return "" }
    foreach ($line in [System.IO.File]::ReadAllLines($FilePath)) {
        $trimmed = $line.Trim()
        if ($trimmed.StartsWith("#") -or -not $trimmed.Contains("=")) { continue }
        $idx = $trimmed.IndexOf("=")
        $k = $trimmed.Substring(0, $idx).Trim()
        if ($k -eq $Key) {
            $v = $trimmed.Substring($idx + 1).Trim()
            $v = $v.Replace("\:", ":").Replace("\=", "=").Replace("\\", "\")
            return $v
        }
    }
    return ""
}

function Set-LocalProps([string]$FilePath, [hashtable]$Updates) {
    $lines = New-Object System.Collections.Generic.List[string]
    if (Test-Path $FilePath) {
        foreach ($l in [System.IO.File]::ReadAllLines($FilePath)) {
            $lines.Add($l)
        }
    }
    foreach ($key in $Updates.Keys) {
        $val = [string]$Updates[$key]
        $escapedVal = $val.Replace("\", "\\")
        $newLine = "$key=$escapedVal"
        $found = $false
        for ($i = 0; $i -lt $lines.Count; $i++) {
            $t = $lines[$i].Trim()
            if (-not $t.StartsWith("#") -and $t -match ("^" + [regex]::Escape($key) + "\s*=")) {
                $lines[$i] = $newLine
                $found = $true
                break
            }
        }
        if (-not $found) {
            $lines.Add($newLine)
        }
    }
    $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
    [System.IO.File]::WriteAllLines($FilePath, $lines, $utf8NoBom)
}

# 1. 解析 JAVA_HOME 与 Android SDK
$javaHome = Resolve-JavaHome
$sdkDir = Resolve-AndroidSdk
$existingSdkProp = Read-LocalProp $LocalPropsPath "sdk.dir"
if ([string]::IsNullOrWhiteSpace($existingSdkProp) -and -not [string]::IsNullOrWhiteSpace($sdkDir)) {
    Set-LocalProps $LocalPropsPath @{ "sdk.dir" = $sdkDir }
}
elseif (-not [string]::IsNullOrWhiteSpace($existingSdkProp)) {
    $sdkDir = $existingSdkProp
}

# 2. 解析版本号
if ([string]::IsNullOrWhiteSpace($Version)) {
    $gitTag = (& git -C $RootDir describe --tags --exact-match 2>$null)
    if ($LASTEXITCODE -eq 0 -and -not [string]::IsNullOrWhiteSpace($gitTag)) {
        $Version = $gitTag.Trim()
    }
    else {
        $Version = "v2.0.0"
    }
}
$verName = $Version.TrimStart('v')
$baseVer = ($verName -split '-')[0]
$parts = $baseVer -split '\.'
$major = if ($parts.Count -ge 1 -and $parts[0] -match '^\d+$') { [int]$parts[0] } else { 2 }
$minor = if ($parts.Count -ge 2 -and $parts[1] -match '^\d+$') { [int]$parts[1] } else { 0 }
$patch = if ($parts.Count -ge 3 -and $parts[2] -match '^\d+$') { [int]$parts[2] } else { 0 }
$verCode = $major * 10000 + $minor * 100 + $patch

# 3. 解析内置服务器地址与注册口令
$prevUrl = Read-LocalProp $LocalPropsPath "agent.serverUrl"
$prevToken = Read-LocalProp $LocalPropsPath "agent.enrollmentToken"

$hasServerUrlParam = $PSBoundParameters.ContainsKey("ServerUrl")
$hasTokenParam = $PSBoundParameters.ContainsKey("EnrollmentToken")

$resolvedUrl = ""
$resolvedToken = ""
$shouldSaveProps = ($SaveToLocalProperties -or $SaveDefault.IsPresent) -and (-not $NoSave.IsPresent)

if ($ClearServerUrl) {
    $resolvedUrl = ""
    $resolvedToken = ""
    # -ClearServerUrl 默认不覆盖开发者保存在 local.properties 中的常用地址，除非显式传了 -SaveDefault
    if (-not $SaveDefault.IsPresent) {
        $shouldSaveProps = $false
    }
}
elseif ($hasServerUrlParam -or $NonInteractive) {
    if ($hasServerUrlParam) {
        $resolvedUrl = if ($ServerUrl -eq "-") { "" } else { $ServerUrl.Trim().TrimEnd('/') }
    }
    elseif (-not [string]::IsNullOrWhiteSpace($env:AGENT_SERVER_URL)) {
        $resolvedUrl = $env:AGENT_SERVER_URL.Trim().TrimEnd('/')
    }
    else {
        $resolvedUrl = $prevUrl
    }

    if ($hasTokenParam) {
        $resolvedToken = if ($EnrollmentToken -eq "-") { "" } else { $EnrollmentToken.Trim() }
    }
    elseif (-not [string]::IsNullOrWhiteSpace($env:AGENT_ENROLLMENT_TOKEN)) {
        $resolvedToken = $env:AGENT_ENROLLMENT_TOKEN.Trim()
    }
    elseif (-not [string]::IsNullOrWhiteSpace($resolvedUrl)) {
        $resolvedToken = $prevToken
    }
}
else {
    Write-Host "============================================================" -ForegroundColor Cyan
    Write-Host "PhoneManager Android Agent 本地快捷打包向导" -ForegroundColor Cyan
    Write-Host "============================================================" -ForegroundColor Cyan
    $urlHint = if ([string]::IsNullOrWhiteSpace($prevUrl)) { "当前为空，直接回车打通用空地址包" } else { "回车沿用: $prevUrl | 输入 - 打空地址通用包" }
    $inUrl = Read-Host "1. 内置服务器地址 ($urlHint)"
    if ([string]::IsNullOrWhiteSpace($inUrl)) {
        $resolvedUrl = $prevUrl
    }
    elseif ($inUrl.Trim() -eq "-") {
        $resolvedUrl = ""
    }
    else {
        $resolvedUrl = $inUrl.Trim().TrimEnd('/')
    }

    if (-not [string]::IsNullOrWhiteSpace($resolvedUrl)) {
        $defaultTokDisplay = if ([string]::IsNullOrWhiteSpace($prevToken)) { "PM-DEFAULT-ENROLL-2026" } else { $prevToken }
        $inTok = Read-Host "2. 内置首次注册口令 (回车使用: $defaultTokDisplay | 输入 - 留空)"
        if ([string]::IsNullOrWhiteSpace($inTok)) {
            $resolvedToken = $defaultTokDisplay
        }
        elseif ($inTok.Trim() -eq "-") {
            $resolvedToken = ""
        }
        else {
            $resolvedToken = $inTok.Trim()
        }
    }
}

$originalLocalPropsRaw = if (Test-Path $LocalPropsPath) { [System.IO.File]::ReadAllText($LocalPropsPath) } else { $null }
$needRestoreLocalProps = $false

if ($shouldSaveProps) {
    Set-LocalProps $LocalPropsPath @{
        "agent.serverUrl"       = $resolvedUrl
        "agent.enrollmentToken" = $resolvedToken
    }
}
elseif ($ClearServerUrl -and (Test-Path $LocalPropsPath)) {
    # 临时清空 local.properties 中的 agent.* 以确保即使构建脚本读取 local.properties 也 100% 产出空地址通用包
    $needRestoreLocalProps = $true
    Set-LocalProps $LocalPropsPath @{
        "agent.serverUrl"       = ""
        "agent.enrollmentToken" = ""
    }
}

$urlDisplay = if ([string]::IsNullOrWhiteSpace($resolvedUrl)) { "<空 - GitHub 通用包（手机升级保留原地址）>" } else { $resolvedUrl }
$tokDisplay = if ([string]::IsNullOrWhiteSpace($resolvedToken)) { "<空>" } else { $resolvedToken }

Write-Host "============================================================" -ForegroundColor Cyan
Write-Host "开始编译 PhoneManager Android Agent (R8 Release)" -ForegroundColor Cyan
Write-Host "============================================================" -ForegroundColor Cyan
Write-Host "JAVA_HOME      : $javaHome"
Write-Host "版本           : $verName (versionCode=$verCode)"
Write-Host "内置服务器地址 : $urlDisplay"
Write-Host "内置注册口令   : $tokDisplay"
Write-Host ""

$prevJavaHome = $env:JAVA_HOME
$prevAgentUrl = $env:AGENT_SERVER_URL
$prevAgentTok = $env:AGENT_ENROLLMENT_TOKEN

Push-Location $AndroidDir
try {
    $env:JAVA_HOME = $javaHome
    $env:AGENT_SERVER_URL = $resolvedUrl
    $env:AGENT_ENROLLMENT_TOKEN = $resolvedToken

    .\gradlew.bat assembleRelease `
        "-PversionName=$verName" `
        "-PversionCode=$verCode" `
        "-PagentServerUrl=$resolvedUrl" `
        "-PagentEnrollmentToken=$resolvedToken" `
        --no-daemon

    if ($LASTEXITCODE -ne 0) {
        throw "Gradle assembleRelease 编译失败，退出码：$LASTEXITCODE"
    }
}
finally {
    Pop-Location
    $env:JAVA_HOME = $prevJavaHome
    $env:AGENT_SERVER_URL = $prevAgentUrl
    $env:AGENT_ENROLLMENT_TOKEN = $prevAgentTok
    if ($needRestoreLocalProps -and $null -ne $originalLocalPropsRaw) {
        $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
        [System.IO.File]::WriteAllText($LocalPropsPath, $originalLocalPropsRaw, $utf8NoBom)
    }
}

if (-not (Test-Path $DistDir)) {
    New-Item -ItemType Directory -Path $DistDir -Force | Out-Null
}

$apkSrc = Get-ChildItem (Join-Path $AndroidDir "app\build\outputs\apk\release") -Filter "*.apk" | Select-Object -First 1
if (-not $apkSrc) {
    throw "未找到编译产出的 Release APK 文件"
}

$apkOut = Join-Path $DistDir "PhoneManager-Agent-$Version-release.apk"
Copy-Item -Path $apkSrc.FullName -Destination $apkOut -Force

# 校验 0 原生 .so 动态库
Add-Type -AssemblyName System.IO.Compression.FileSystem
$zip = [System.IO.Compression.ZipFile]::OpenRead($apkOut)
try {
    $soEntries = @($zip.Entries | Where-Object { $_.FullName.EndsWith(".so", [System.StringComparison]::OrdinalIgnoreCase) })
    if ($soEntries.Count -gt 0) {
        throw "严禁打包原生 .so 库，检测到：$($soEntries.FullName -join ', ')"
    }
}
finally {
    $zip.Dispose()
}

$apkBytes = (Get-Item $apkOut).Length
$apkKB = [math]::Round($apkBytes / 1KB, 2)
$apkHash = (Get-FileHash -Path $apkOut -Algorithm SHA256).Hash.ToLowerInvariant()

# 提取 APK 签名证书的企业扫码 SIGNATURE_CHECKSUM
$sigChecksum = ""
if (-not [string]::IsNullOrWhiteSpace($sdkDir)) {
    $btDir = Join-Path $sdkDir "build-tools"
    if (Test-Path $btDir) {
        $apksigner = Get-ChildItem $btDir -Recurse -Filter "apksigner.bat" -ErrorAction SilentlyContinue |
            Sort-Object FullName -Descending | Select-Object -First 1
        if ($apksigner) {
            $prevJh = $env:JAVA_HOME
            $env:JAVA_HOME = $javaHome
            try {
                $certOut = (& $apksigner.FullName verify --print-certs $apkOut 2>$null) -join "`n"
                if ($certOut -match 'certificate SHA-256 digest:\s*([0-9a-fA-F]{64})') {
                    $hex = $Matches[1]
                    $raw = New-Object byte[] 32
                    for ($i = 0; $i -lt 32; $i++) {
                        $raw[$i] = [Convert]::ToByte($hex.Substring($i * 2, 2), 16)
                    }
                    $sigChecksum = [Convert]::ToBase64String($raw).Replace('+', '-').Replace('/', '_').TrimEnd('=')
                }
            }
            finally {
                $env:JAVA_HOME = $prevJh
            }
        }
    }
}

Write-Host ""
Write-Host "============================================================" -ForegroundColor Green
Write-Host "[成功] Android Agent Release APK 构建完成" -ForegroundColor Green
Write-Host "============================================================" -ForegroundColor Green
Write-Host "输出文件           : $apkOut"
Write-Host "安装包体积         : $apkKB KB ($apkBytes B, 0 个 .so 原生库)"
Write-Host "APK SHA-256        : $apkHash"
Write-Host "内置服务器地址     : $urlDisplay"
if (-not [string]::IsNullOrWhiteSpace($sigChecksum)) {
    Write-Host "SIGNATURE_CHECKSUM : $sigChecksum" -ForegroundColor Yellow
}
Write-Host ""
