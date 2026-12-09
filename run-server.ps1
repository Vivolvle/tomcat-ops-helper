# Boots server.exe with server.json from this directory. Open in a separate
# terminal; Ctrl+C stops it.

param([switch]$PassThru)

$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot
if ($PassThru) {
    return Start-Process -FilePath ".\bin\server.exe" -ArgumentList '-config', '.\server.json' -NoNewWindow -PassThru
}
& ".\bin\server.exe" -config ".\server.json"
