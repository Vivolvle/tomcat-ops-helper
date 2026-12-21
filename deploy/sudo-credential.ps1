function Get-EncryptedSudoCredential {
    param(
        [Parameter(Mandatory)][string]$CredentialFile,
        [Parameter(Mandatory)][string]$PublicKey,
        [switch]$LastLine
    )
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
