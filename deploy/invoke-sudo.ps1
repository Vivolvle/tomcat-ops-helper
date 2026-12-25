[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$ClientId,
    [Parameter(Mandatory)][string[]]$Command,
    [Parameter(Mandatory)][string]$CredentialFile,
    [string]$CredentialKey,
    [switch]$LastLine,
    [string]$WorkDir,
    [ValidateRange(1,240)][int]$Timeout = 60,
    [ValidateRange(1,65535)][int]$BridgePort = 7777
)
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\sudo-credential.ps1"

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

$arguments.sudo_ticket = $challenge.ticket
$arguments.sudo_ciphertext = Get-EncryptedSudoCredential -CredentialFile $CredentialFile -PublicKey $challenge.public_key_spki -CredentialKey $CredentialKey -LastLine:$LastLine
$arguments.timeout = $Timeout
Invoke-HelperTool -Name 'exec' -Arguments $arguments
