[CmdletBinding(DefaultParameterSetName='Handle')]
param(
    [Parameter(Mandatory)][string]$ClientId,
    [Parameter(Mandatory, ParameterSetName='Handle')][string]$Handle,
    [Parameter(Mandatory, ParameterSetName='Artifact')][string]$ArtifactKey,
    [Parameter(ParameterSetName='Artifact')][string]$SudoCredentialFile,
    [Parameter(ParameterSetName='Artifact')][string]$CredentialKey,
    [Parameter(ParameterSetName='Artifact')][switch]$LastLine,
    [Parameter(Mandatory)][string]$OutputPath,
    [ValidateRange(1,65535)][int]$BridgePort = 7777,
    [ValidateRange(1,600)][int]$WaitSeconds = 315
)
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\sudo-credential.ps1"

function Invoke-DownloadAction($Action, $Arguments) {
    $body = @{
        client_id = $ClientId
        action = $Action
        params = $Arguments
        timeout = 30
    } | ConvertTo-Json -Depth 4 -Compress
    $response = Invoke-RestMethod -Uri "http://127.0.0.1:$BridgePort/command" -Method Post -ContentType 'application/json' -Body $body -TimeoutSec 35
    if (-not $response.success) { throw $response.error }
    return $response.data
}

$destination = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutputPath)
if (Test-Path -LiteralPath $destination) { throw 'Output already exists.' }
$directory = [IO.Path]::GetDirectoryName($destination)
if (-not [IO.Directory]::Exists($directory)) { throw 'Output directory does not exist.' }

$deadline = [DateTime]::UtcNow.AddSeconds($WaitSeconds)
if ($ArtifactKey) {
    $job = Invoke-DownloadAction 'platform_artifact_download' @{ artifact_key = $ArtifactKey }
    $Handle = $job.handle
}
$usedSudo = $false
do {
    $status = Invoke-DownloadAction 'platform_download_status' @{ handle = $Handle }
    if ($status.status -eq 'ready') { break }
    if ($status.status -eq 'failed') { throw $status.error }
    if ($status.status -eq 'sudo_required') {
        if ($usedSudo) { throw 'Sudo was requested again after authorization.' }
        if (-not $SudoCredentialFile) { throw 'This original requires sudo. Run in PowerShell 7 with -ArtifactKey and -SudoCredentialFile.' }
        $authorization = @{
            artifact_key = $ArtifactKey
            sudo_ticket = $status.sudo_challenge.ticket
            sudo_ciphertext = Get-EncryptedSudoCredential -CredentialFile $SudoCredentialFile -PublicKey $status.sudo_challenge.public_key_spki -CredentialKey $CredentialKey -LastLine:$LastLine
        }
        Invoke-DownloadAction 'platform_download_close' @{ handle = $Handle } | Out-Null
        $job = Invoke-DownloadAction 'platform_artifact_download' $authorization
        $Handle = $job.handle
        $usedSudo = $true
        continue
    }
    if ($status.status -ne 'running') { throw 'Unexpected download status.' }
    if ([DateTime]::UtcNow -ge $deadline) { throw 'Timed out waiting for the helper download.' }
    Start-Sleep -Milliseconds 500
} while ($true)

if ($null -eq $status.bytes -or $status.bytes -lt 0 -or $status.sha256 -notmatch '^[a-f0-9]{64}$') {
    throw 'The helper did not provide a valid size and checksum.'
}
$tempPath = Join-Path $directory ('.helper-download-' + [guid]::NewGuid().ToString('N') + '.part')
$stream = [IO.File]::Open($tempPath, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::None)
try {
    try {
        $offset = [long]0
        while ($offset -lt $status.bytes) {
            $chunk = Invoke-DownloadAction 'platform_download_chunk' @{ handle = $Handle; offset = $offset }
            $bytes = [Convert]::FromBase64String($chunk.data)
            if ($chunk.offset -ne $offset -or $bytes.Length -eq 0 -or $bytes.Length -gt ($status.bytes - $offset)) {
                throw 'Invalid chunk offset or size.'
            }
            $stream.Write($bytes, 0, $bytes.Length)
            $offset += $bytes.Length
        }
    } finally {
        $stream.Dispose()
    }
    $hash = [Security.Cryptography.SHA256]::Create()
    try {
        $readStream = [IO.File]::OpenRead($tempPath)
        try {
            $checksum = [BitConverter]::ToString($hash.ComputeHash($readStream)).Replace('-', '')
        } finally {
            $readStream.Dispose()
        }
    } finally {
        $hash.Dispose()
    }
    if ($checksum -ne $status.sha256) {
        throw 'Download SHA-256 mismatch.'
    }
    [IO.File]::Move($tempPath, $destination)
} finally {
    if (Test-Path -LiteralPath $tempPath) { Remove-Item -LiteralPath $tempPath -Force }
}

try {
    Invoke-DownloadAction 'platform_download_close' @{ handle = $Handle } | Out-Null
} catch {
    Write-Warning 'The file was verified locally. The temporary download handle will expire on the helper.'
}
[pscustomobject]@{
    path = $destination
    file_name = $status.file_name
    content_type = $status.content_type
    bytes = $status.bytes
    sha256 = $status.sha256
    source = $status.source
}
