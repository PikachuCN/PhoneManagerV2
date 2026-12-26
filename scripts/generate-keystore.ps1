<#
.SYNOPSIS
    生成 PhoneManager Android Agent 固定企业签名密钥（Keystore），并计算
    GitHub Actions Secrets 所需的 Base64 编码及 Android Enterprise 开箱扫码配机所需的 SIGNATURE_CHECKSUM。

.EXAMPLE
    .\scripts\generate-keystore.ps1
    .\scripts\generate-keystore.ps1 -OutputPath ".\secrets\phonemanager-release.jks" -Alias "phonemanager"
#>
[CmdletBinding()]
param(
    [string]$OutputPath = ".\android\phonemanager-v2.keystore",
    [string]$Alias = "phonemanager_v2",
    [string]$StorePassword = "",
    [string]$KeyPassword = "",
    [string]$DName = "CN=PhoneManager Enterprise, OU=IT Operations, O=MCMS, L=Shenzhen, ST=Guangdong, C=CN",
    [int]$ValidityDays = 36500,
    [switch]$Force
)

$ErrorActionPreference = "Stop"

function Resolve-Keytool {
    $cmd = Get-Command keytool -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }

    $candidates = @()
    if (-not [string]::IsNullOrWhiteSpace($env:JAVA_HOME)) {
        $candidates += (Join-Path $env:JAVA_HOME "bin\keytool.exe")
    }
    $candidates += @(
        "C:\Program Files\Android\Android Studio\jbr\bin\keytool.exe",
        "C:\Program Files\Android\Android Studio\jre\bin\keytool.exe"
    )
    foreach ($dir in @("C:\Program Files\Java", "C:\Program Files\Eclipse Adoptium", "C:\Program Files\Microsoft")) {
        if (Test-Path $dir) {
            Get-ChildItem $dir -Directory -ErrorAction SilentlyContinue | ForEach-Object {
                $candidates += (Join-Path $_.FullName "bin\keytool.exe")
            }
        }
    }
    foreach ($path in $candidates) {
        if ($path -and (Test-Path $path)) { return $path }
    }
    throw "未找到 keytool，请安装 JDK 17+ 或配置 JAVA_HOME。"
}

function New-RandomPassword([int]$Length = 24) {
    $chars = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
    $bytes = New-Object byte[] $Length
    [System.Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($bytes)
    $sb = New-Object System.Text.StringBuilder
    foreach ($b in $bytes) {
        [void]$sb.Append($chars[$b % $chars.Length])
    }
    return $sb.ToString()
}

$keytool = Resolve-Keytool
$fullOutputPath = [System.IO.Path]::GetFullPath($OutputPath)
$outputDir = Split-Path -Parent $fullOutputPath
if (-not (Test-Path $outputDir)) {
    New-Item -ItemType Directory -Path $outputDir -Force | Out-Null
}

if (Test-Path $fullOutputPath) {
    if (-not $Force) {
        throw "密钥文件已存在：$fullOutputPath。如需覆盖请添加 -Force 参数（警告：更换签名会导致已安装设备无法直接覆盖升级！）。"
    }
    Remove-Item -Path $fullOutputPath -Force
}

if ([string]::IsNullOrWhiteSpace($StorePassword)) {
    $StorePassword = New-RandomPassword 24
}
if ([string]::IsNullOrWhiteSpace($KeyPassword)) {
    $KeyPassword = $StorePassword
}

Write-Host "============================================================" -ForegroundColor Cyan
Write-Host "PhoneManager Android Agent 固定企业签名密钥生成工具" -ForegroundColor Cyan
Write-Host "============================================================" -ForegroundColor Cyan
Write-Host "Keytool  : $keytool"
Write-Host "输出路径 : $fullOutputPath"
Write-Host "密钥别名 : $Alias"
Write-Host "有效期   : $ValidityDays 天"

& $keytool -genkeypair `
    -v `
    -storetype PKCS12 `
    -keystore $fullOutputPath `
    -alias $Alias `
    -keyalg RSA `
    -keysize 2048 `
    -validity $ValidityDays `
    -storepass $StorePassword `
    -keypass $KeyPassword `
    -dname $DName | Out-Null

if ($LASTEXITCODE -ne 0) {
    throw "keytool 生成密钥失败，退出码：$LASTEXITCODE"
}

# 导出 DER 证书并计算 Android Enterprise QR Provisioning 所需的 SIGNATURE_CHECKSUM
# 规范：对签名证书 DER 字节取 SHA-256 原始摘要，再做 URL-safe Base64 编码并去除 '=' 填充
$tempCer = [System.IO.Path]::GetTempFileName()
try {
    & $keytool -exportcert `
        -keystore $fullOutputPath `
        -alias $Alias `
        -storepass $StorePassword `
        -file $tempCer | Out-Null

    if ($LASTEXITCODE -ne 0) {
        throw "keytool 导出证书失败，退出码：$LASTEXITCODE"
    }

    $certBytes = [System.IO.File]::ReadAllBytes($tempCer)
    $sha256 = [System.Security.Cryptography.SHA256]::Create()
    $digest = $sha256.ComputeHash($certBytes)
    $sha256.Dispose()

    $sha256Hex = ($digest | ForEach-Object { $_.ToString("X2") }) -join ":"
    $signatureChecksum = [Convert]::ToBase64String($digest).Replace('+', '-').Replace('/', '_').TrimEnd('=')
}
finally {
    if (Test-Path $tempCer) { Remove-Item -Path $tempCer -Force }
}

$keystoreBytes = [System.IO.File]::ReadAllBytes($fullOutputPath)
$keystoreBase64 = [Convert]::ToBase64String($keystoreBytes)

Write-Host ""
Write-Host "[成功] 签名密钥已生成，请妥善加密离线备份，严禁提交到 Git 仓库！" -ForegroundColor Green
Write-Host ""
Write-Host "------------------------------------------------------------" -ForegroundColor Yellow
Write-Host "1. Android Enterprise 开箱扫码配机签名校验和 (SIGNATURE_CHECKSUM)" -ForegroundColor Yellow
Write-Host "------------------------------------------------------------" -ForegroundColor Yellow
Write-Host "SHA-256 (HEX)      : $sha256Hex"
Write-Host "SIGNATURE_CHECKSUM : $signatureChecksum" -ForegroundColor Green
Write-Host "说明：将 SIGNATURE_CHECKSUM 填入管理后台「新机配机中心 → 企业模式配机二维码」的签名校验和字段。"
Write-Host ""
Write-Host "------------------------------------------------------------" -ForegroundColor Yellow
Write-Host "2. GitHub Actions Secrets 配置项（用于 release.yml 自动签名发版）" -ForegroundColor Yellow
Write-Host "------------------------------------------------------------" -ForegroundColor Yellow
Write-Host "ANDROID_KEY_ALIAS         = $Alias"
Write-Host "ANDROID_KEYSTORE_PASSWORD = $StorePassword"
Write-Host "ANDROID_KEY_PASSWORD      = $KeyPassword"
Write-Host "ANDROID_KEYSTORE_BASE64   ="
Write-Host $keystoreBase64
Write-Host ""
Write-Host "------------------------------------------------------------" -ForegroundColor Yellow
Write-Host "3. 本地构建环境变量参考（PowerShell，与 android/app/build.gradle.kts 对齐）" -ForegroundColor Yellow
Write-Host "------------------------------------------------------------" -ForegroundColor Yellow
Write-Host "`$env:ANDROID_KEYSTORE_FILE     = `"$fullOutputPath`""
Write-Host "`$env:ANDROID_KEYSTORE_PASSWORD = `"$StorePassword`""
Write-Host "`$env:ANDROID_KEY_ALIAS         = `"$Alias`""
Write-Host "`$env:ANDROID_KEY_PASSWORD      = `"$KeyPassword`""
Write-Host ""
