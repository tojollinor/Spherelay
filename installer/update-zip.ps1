param(
    [Parameter(Mandatory)][string]$Executable,
    [Parameter(Mandatory)][string]$Archive,
    [switch]$RequireSignature
)
$ErrorActionPreference = 'Stop'
$binary = Get-Item -LiteralPath $Executable
if ($binary.Name -notmatch '^Spherelay-([0-9]+\.[0-9]+\.[0-9]+)-Windows-x64\.exe$') {
    throw 'Unerwarteter Name der Spherelay-Programmdatei.'
}
$version = $Matches[1]
$keyName = 'SpherelayLocalReleaseSigningV1'
if (![Security.Cryptography.CngKey]::Exists($keyName)) {
    if ($RequireSignature) { throw 'Der lokale Spherelay-Signaturschlüssel fehlt in diesem Windows-Konto.' }
    Compress-Archive -LiteralPath $binary.FullName -DestinationPath $Archive -Force
    return
}
$key = [Security.Cryptography.CngKey]::Open($keyName)
$rsa = [Security.Cryptography.RSACng]::new($key)
$dir = New-Item -ItemType Directory -Path (Join-Path ([IO.Path]::GetTempPath()) ('spherelay-sign-' + [Guid]::NewGuid().ToString('N')))
$manifest = Join-Path $dir.FullName 'spherelay-update.json'
try {
    $digest = (Get-FileHash -LiteralPath $binary.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
    $length = $binary.Length.ToString([Globalization.CultureInfo]::InvariantCulture)
    $data = [Text.Encoding]::UTF8.GetBytes("Spherelay Windows x64 Update v1`n$version`n$length`n$digest`n")
    $signature = $rsa.SignData($data, [Security.Cryptography.HashAlgorithmName]::SHA256, [Security.Cryptography.RSASignaturePadding]::Pkcs1)
    @{version=$version;size=$binary.Length;sha256=$digest;signature=[Convert]::ToBase64String($signature)} |
        ConvertTo-Json -Compress | Set-Content -LiteralPath $manifest -Encoding ascii
    Compress-Archive -LiteralPath $binary.FullName,$manifest -DestinationPath $Archive -Force
} finally {
    if (Test-Path -LiteralPath $manifest) { Remove-Item -LiteralPath $manifest }
    Remove-Item -LiteralPath $dir.FullName
    $rsa.Dispose()
    $key.Dispose()
}
