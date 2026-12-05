# 用固定的 20 年自签证书「LemuniDrive Code Signing」给 Windows 程序做 Authenticode 签名并核对（docs/desktop.md §13）。
# 证书与发版同一张：GitHub Secrets WINDOWS_CERT_PFX_BASE64 / WINDOWS_CERT_PASSWORD，本机备份 ~/.lemuni-drive-secrets/windows/。
# 每次都必须是这张证书：换证书后系统与安全软件会把它当成另一个发布者，在线升级也不认。
#
# 用法：powershell -NoProfile -ExecutionPolicy Bypass -File scripts/win-sign.ps1 <文件>...
# 环境变量：
#   LEMUNI_WIN_CERT_PFX       PFX 文件路径
#   LEMUNI_WIN_CERT_PASSWORD  PFX 密码（只从环境变量读，不出现在命令行）
# 文件带 UTF-8 BOM：Windows PowerShell 5.1 读无 BOM 的文件会把中文当 ANSI 解析。
# 不打时间戳（不依赖外部时间戳服务）：签名在证书有效期内（到 2046-12-05）有效。
param([Parameter(Mandatory = $true, ValueFromRemainingArguments = $true)][string[]]$Files)
$ErrorActionPreference = 'Stop'

# 证书指纹（SHA-1，公开信息）：签名后逐个核对，防止用错证书
$Expected = 'A3CFC9FD68FFFDA8850131266F6FA2835F36F8AB'

$pfx = $env:LEMUNI_WIN_CERT_PFX
if (-not $pfx -or -not (Test-Path -LiteralPath $pfx)) { throw "没有签名证书（LEMUNI_WIN_CERT_PFX）" }
$flags = [System.Security.Cryptography.X509Certificates.X509KeyStorageFlags]::UserKeySet
$cert = New-Object System.Security.Cryptography.X509Certificates.X509Certificate2($pfx, $env:LEMUNI_WIN_CERT_PASSWORD, $flags)
if ($cert.Thumbprint -ne $Expected) { throw "证书不对：指纹 $($cert.Thumbprint)，应为 $Expected" }
if (-not $cert.HasPrivateKey) { throw "PFX 里没有私钥" }

foreach ($f in $Files) {
    $r = Set-AuthenticodeSignature -LiteralPath $f -Certificate $cert -HashAlgorithm SHA256
    # 自签证书不在受信任根里，状态是 UnknownError（链不受信任）而不是 Valid；内容被改过会是 HashMismatch
    $s = Get-AuthenticodeSignature -LiteralPath $f
    if ($s.Status -notin @('Valid', 'UnknownError') -or -not $s.SignerCertificate -or $s.SignerCertificate.Thumbprint -ne $Expected) {
        throw "签名失败：$f（$($r.Status) / $($s.Status) $($s.StatusMessage)）"
    }
    Write-Output "已签名：$f"
}
