param([string]$Tools = 'D:\tools')
$ErrorActionPreference = 'Stop'
Set-Location "$PSScriptRoot\.."
$win = 'out\helper-windows-amd64'
$linux = 'out\helper-linux-amd64'
New-Item -ItemType Directory -Force -Path $win,$linux,dist | Out-Null
Copy-Item bin\helper.exe,bin\helper-gui.exe $win
Copy-Item config.example.json "$win\config.json"
Copy-Item deploy\helper-client-README.md "$win\README.md"
Set-Content "$win\run-helper.bat" -Encoding Ascii -Value '@echo off','cd /d "%~dp0"','helper.exe -config config.json'
Set-Content "$win\run-helper.ps1" -Encoding Ascii -Value 'Set-Location $PSScriptRoot','& .\helper.exe -config config.json'
Copy-Item bin\helper $linux
Copy-Item deploy\config.linux.example.json "$linux\config.json"
[IO.File]::WriteAllText("$PWD\$linux\start.sh",([IO.File]::ReadAllText("$PSScriptRoot\start.sh").Replace([string][char]13,'')))
[IO.File]::WriteAllText("$PWD\$linux\linux-release.sh",([IO.File]::ReadAllText("$PSScriptRoot\linux-release.sh").Replace([string][char]13,'')))
Copy-Item deploy\linux-release.md "$linux\linux-release.md"
$zip = 'dist\helper-windows-amd64.zip'
$tgz = 'dist\helper-linux-amd64.tar.gz'
tar.exe -a -cf $zip -C $win helper.exe helper-gui.exe run-helper.bat run-helper.ps1 config.json README.md
if ($LASTEXITCODE) { throw 'zip failed' }
tar.exe -czf $tgz -C $linux helper start.sh config.json linux-release.sh linux-release.md
if ($LASTEXITCODE) { throw 'tar failed' }

function Get-BundleHash($Path) {
    $sha = [Security.Cryptography.SHA256]::Create()
    $stream = [IO.File]::OpenRead((Resolve-Path -LiteralPath $Path).Path)
    try { return [BitConverter]::ToString($sha.ComputeHash($stream)).Replace('-','') }
    finally { $stream.Dispose(); $sha.Dispose() }
}
function Sync-VerifiedFile($Source,$Dest) {
    Copy-Item -LiteralPath $Source -Destination $Dest -Force
    $hash = Get-BundleHash $Source
    if ($hash -ne (Get-BundleHash $Dest)) { throw "SHA256 mismatch $Dest" }
    Write-Output "$hash  $Dest"
}
foreach ($pair in @(@($win,'helper-client'),@($linux,'helper-client-linux'))) {
    $src,$name = $pair
    $dir = Join-Path $Tools $name
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    $files = if ($src -eq $win) { 'helper.exe','helper-gui.exe','run-helper.bat','run-helper.ps1','README.md','config.json' } else { 'helper','start.sh','config.json','linux-release.sh','linux-release.md' }
    foreach ($file in $files) {
        $dest = Join-Path $dir $file
        if ((Test-Path $dest) -and ($file -eq 'config.json' -or ($src -eq $win -and $file -notlike '*.exe'))) { continue }
        Sync-VerifiedFile "$src\$file" $dest
    }
}
Sync-VerifiedFile $zip "$Tools\helper-windows-amd64.zip"
Sync-VerifiedFile $tgz "$Tools\helper-linux-amd64.tar.gz"
