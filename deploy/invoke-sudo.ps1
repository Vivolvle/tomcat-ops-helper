[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$ClientId,
    [Parameter(Mandatory)][string[]]$Command,
    [Parameter(Mandatory)][string]$CredentialFile,
    [switch]$LastLine,
    [string]$WorkDir,
    [ValidateRange(1,240)][int]$Timeout = 60,
    [ValidateRange(1,65535)][int]$BridgePort = 7777
)
$ErrorActionPreference = 'Stop'

function Invoke-HelperTool($Name, $Arguments) {
    $body = @{
        jsonrpc = '2.0'
        method = 'tools/call'
        id = [guid]::NewGuid().ToString()
        params = @{ name = $Name; client_id = $ClientId; arguments = $Arguments }
    } | ConvertTo-Json -Depth 8 -Compress
    $response = Invoke-RestMethod -Uri "http://127.0.0.1:$BridgePort/mcp/call" -Method Post -ContentType 'application/json; charset=utf-8' -Body $body -TimeoutSec ($Timeout + 15)
    if ($response.error) { throw $response.error.message }
    return $response.result.data
}

$arguments = @{ sudo_argv = $Command }
if ($WorkDir) { $arguments.work_dir = $WorkDir }
$challenge = Invoke-HelperTool -Name 'sudo_challenge' -Arguments $arguments

$credentialPath = (Resolve-Path -LiteralPath $CredentialFile).Path
$passwordLines = @(
    if ($LastLine) {
        [IO.File]::ReadLines($credentialPath) | Where-Object { ![string]::IsNullOrWhiteSpace($_) } | Select-Object -Last 1
    } else {
        foreach ($line in [IO.File]::ReadLines($credentialPath)) {
            if ($line -match '^\s*(?:sudo\s*)?(?:password|密码)\s*[:：=]\s*(.+?)\s*$') {
                $Matches[1]
            }
        }
    }
)
if ($passwordLines.Count -ne 1) { throw 'The selected credential format must yield exactly one password' }
$passwordBytes = [Text.Encoding]::UTF8.GetBytes($passwordLines[0])
$rsa = [Security.Cryptography.RSA]::Create()
try {
    $bytesRead = 0
    $rsa.ImportSubjectPublicKeyInfo([Convert]::FromBase64String($challenge.public_key_spki), [ref]$bytesRead)
    $ciphertext = $rsa.Encrypt($passwordBytes, [Security.Cryptography.RSAEncryptionPadding]::OaepSHA256)
    $arguments.sudo_ticket = $challenge.ticket
    $arguments.sudo_ciphertext = [Convert]::ToBase64String($ciphertext)
    $arguments.timeout = $Timeout
} finally {
    [Array]::Clear($passwordBytes, 0, $passwordBytes.Length)
    $passwordLines = $null
    $line = $null
    Remove-Variable Matches -ErrorAction SilentlyContinue
    $rsa.Dispose()
}
Invoke-HelperTool -Name 'exec' -Arguments $arguments
