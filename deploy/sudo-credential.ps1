function Get-EncryptedSudoCredential {
    param(
        [Parameter(Mandatory)][string]$CredentialFile,
        [Parameter(Mandatory)][string]$PublicKey,
        [string]$CredentialKey,
    [switch]$LastLine
    )
    $credentialPath = (Resolve-Path -LiteralPath $CredentialFile).Path
    $passwordLines = @(
        if ($CredentialKey) {
            if ($LastLine -or $CredentialKey -cnotmatch '^[A-Za-z_][A-Za-z0-9_]*$') {
                throw 'Use one valid -CredentialKey without -LastLine'
            }
            foreach ($line in [IO.File]::ReadLines($credentialPath)) {
                if ($line -cmatch '^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=(.*)$' -and $Matches[1] -ceq $CredentialKey) {
                    $value = $Matches[2].Trim()
                    if ($value.StartsWith('"') -or $value.StartsWith("'")) {
                        if ($value.Length -lt 2 -or $value[-1] -ne $value[0]) { throw 'Invalid quoted credential' }
                        $value = $value.Substring(1, $value.Length - 2)
                    }
                    $value
                }
            }
        } elseif ($LastLine) {
            [IO.File]::ReadLines($credentialPath) | Where-Object { ![string]::IsNullOrWhiteSpace($_) } | Select-Object -Last 1
        } else {
            foreach ($line in [IO.File]::ReadLines($credentialPath)) {
                if ($line -match '^\s*(?:sudo\s*)?(?:password|密码)\s*[:：=]\s*(.+?)\s*$') {
                    $Matches[1]
                }
            }
        }
    )
    if ($passwordLines.Count -ne 1 -or [string]::IsNullOrWhiteSpace($passwordLines[0])) { throw 'The selected credential format must yield exactly one password' }
    if ($LastLine -and $passwordLines[0] -match '^\s*(?:export\s+)?[\w.-]+\s*=') {
        throw 'Possible KEY=value entry. Use -CredentialKey KEY instead of -LastLine'
    }
    $passwordBytes = [Text.Encoding]::UTF8.GetBytes($passwordLines[0])
    $rsa = [Security.Cryptography.RSA]::Create()
    try {
        $bytesRead = 0
        $rsa.ImportSubjectPublicKeyInfo([Convert]::FromBase64String($PublicKey), [ref]$bytesRead)
        $ciphertext = $rsa.Encrypt($passwordBytes, [Security.Cryptography.RSAEncryptionPadding]::OaepSHA256)
        return [Convert]::ToBase64String($ciphertext)
    } finally {
        [Array]::Clear($passwordBytes, 0, $passwordBytes.Length)
        $passwordLines = $null
        $line = $null
        Remove-Variable Matches -ErrorAction SilentlyContinue
        $rsa.Dispose()
    }
}
