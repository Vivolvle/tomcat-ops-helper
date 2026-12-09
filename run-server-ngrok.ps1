$ErrorActionPreference = 'Stop'

$serverProcess = $null
$ngrokProcess = $null
$sessionError = $null

try {
    $ngrok = Get-Command ngrok.exe -CommandType Application -ErrorAction Stop | Select-Object -First 1
    $serverProcess = & "$PSScriptRoot\run-server.ps1" -PassThru
    $deadline = [DateTime]::UtcNow.AddSeconds(15)
    do {
        if ($serverProcess.HasExited) {
            throw 'server.exe exited before listening on port 8444. Check the server log above.'
        }
        $listener = Get-NetTCPConnection -State Listen -LocalPort 8444 -OwningProcess $serverProcess.Id -ErrorAction SilentlyContinue
        if ($listener) { break }
        Start-Sleep -Milliseconds 250
    } while ([DateTime]::UtcNow -lt $deadline)

    if (-not $listener) {
        throw 'server.exe did not listen on port 8444. Check ws_listen in server.json.'
    }

    Write-Host 'Port 8444 is ready. Starting ngrok. Press Ctrl+C to stop both processes.'
    $ngrokProcess = Start-Process -FilePath $ngrok.Source `
        -ArgumentList 'http', '8444', '--url', 'https://lilac-shining-stank.ngrok-free.dev' `
        -NoNewWindow -PassThru

    while (-not $ngrokProcess.HasExited -and -not $serverProcess.HasExited) {
        Start-Sleep -Milliseconds 250
    }
    if ($serverProcess.HasExited -and $serverProcess.ExitCode -ne 0) {
        throw 'server.exe stopped unexpectedly. Check the server log above.'
    }
    if ($ngrokProcess.HasExited -and $ngrokProcess.ExitCode -ne 0) {
        throw 'ngrok stopped unexpectedly. Check the ngrok log above.'
    }
} catch {
    $sessionError = $_
} finally {
    foreach ($process in @($ngrokProcess, $serverProcess)) {
        if ($null -ne $process -and -not $process.HasExited) {
            Stop-Process -InputObject $process -ErrorAction SilentlyContinue
        }
    }
}

if ($sessionError) {
    Write-Host $sessionError.Exception.Message -ForegroundColor Red
    $null = Read-Host 'Press Enter to close'
    exit 1
}
