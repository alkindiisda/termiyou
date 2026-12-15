# Creates (once) a self-signed code-signing certificate and signs a file with it.
# Self-signed: Windows only trusts it on machines where you import the .cer
# (see -Trust). It does not remove SmartScreen warnings for other people.
param(
  [string]$File = "dist\windows\termiyou-desktop.exe",
  [string]$Subject = "CN=Termiyou (self-signed)",
  [string]$CerOut = "dist\windows\termiyou-selfsigned.cer",
  [switch]$Trust   # also trust the certificate on THIS machine (asks for confirmation)
)
$ErrorActionPreference = "Stop"
$cert = Get-ChildItem Cert:\CurrentUser\My -CodeSigningCert | Where-Object { $_.Subject -eq $Subject -and $_.NotAfter -gt (Get-Date) } | Select-Object -First 1
if (-not $cert) {
  $cert = New-SelfSignedCertificate -Type CodeSigningCert -Subject $Subject -KeyAlgorithm RSA -KeyLength 3072 `
    -HashAlgorithm SHA256 -CertStoreLocation Cert:\CurrentUser\My -NotAfter (Get-Date).AddYears(3)
}
Export-Certificate -Cert $cert -FilePath $CerOut | Out-Null
if ($Trust) {
  Import-Certificate -FilePath $CerOut -CertStoreLocation Cert:\CurrentUser\Root | Out-Null
  Import-Certificate -FilePath $CerOut -CertStoreLocation Cert:\CurrentUser\TrustedPublisher | Out-Null
}
$sig = Set-AuthenticodeSignature -FilePath $File -Certificate $cert -HashAlgorithm SHA256
$sig | Format-List Status, StatusMessage, @{n="Signer";e={$_.SignerCertificate.Subject}}
