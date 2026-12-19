<#
.SYNOPSIS
  Instalador Windows de memwallet con verificación SHA-256 obligatoria.
.EXAMPLE
  powershell -File scripts\install.ps1 -LocalArchive .\memwallet.zip -Checksums .\checksums.txt -InstallDir .\tmp\bin
#>
param(
    [string]$Repo = $(if ($env:MEMWALLET_REPO) { $env:MEMWALLET_REPO } else { "rslcia11/memwallet" }),
    [string]$Version = $(if ($env:MEMWALLET_VERSION) { $env:MEMWALLET_VERSION } else { "latest" }),
    [string]$InstallDir = $(if ($env:MEMWALLET_INSTALL_DIR) { $env:MEMWALLET_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA "memwallet\bin" }),
    [string]$LocalArchive = "",
    [string]$Checksums = ""
)

$ErrorActionPreference = "Stop"
$tmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("memwallet-install-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $tmpDir | Out-Null

try {
    if ($LocalArchive -ne "") {
        if ($Checksums -eq "") {
            throw "-Checksums es obligatorio cuando se usa -LocalArchive"
        }
        $archivePath = (Resolve-Path $LocalArchive).Path
        $checksumsPath = (Resolve-Path $Checksums).Path
        $archiveName = Split-Path -Leaf $archivePath
    } else {
        $arch = if ([Environment]::Is64BitOperatingSystem) {
            if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
        } else {
            throw "Arquitectura 32-bit no soportada"
        }
        if ($Version -eq "latest") {
            $release = Invoke-RestMethod -Uri "https://api.github.com/repos/$Repo/releases/latest"
            $Version = $release.tag_name
        }
        $cleanVer = $Version.TrimStart("v")
        $archiveName = "memwallet_${cleanVer}_windows_${arch}.zip"
        $baseUrl = "https://github.com/$Repo/releases/download/$Version"
        $archivePath = Join-Path $tmpDir $archiveName
        $checksumsPath = Join-Path $tmpDir "checksums.txt"
        Invoke-WebRequest -Uri "$baseUrl/$archiveName" -OutFile $archivePath
        Invoke-WebRequest -Uri "$baseUrl/checksums.txt" -OutFile $checksumsPath
    }

    $expected = $null
    foreach ($line in Get-Content $checksumsPath) {
        $parts = ($line.Trim() -split "\s+")
        if ($parts.Length -ge 2) {
            $fileName = $parts[1].TrimStart("*")
            if ($fileName -eq $archiveName) {
                $expected = $parts[0].ToLowerInvariant()
                break
            }
        }
    }
    if (-not $expected) {
        throw "Checksum SHA-256 no encontrado para $archiveName en $checksumsPath"
    }

    $actual = (Get-FileHash -Path $archivePath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($actual -ne $expected) {
        throw "Checksum SHA-256 inválido para $archiveName (esperado=$expected actual=$actual)"
    }

    $extractDir = Join-Path $tmpDir "extract"
    Expand-Archive -Path $archivePath -DestinationPath $extractDir -Force
    $exeSource = Join-Path $extractDir "memwallet.exe"
    if (-not (Test-Path $exeSource)) {
        throw "Binario memwallet.exe no encontrado dentro de $archiveName"
    }

    New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
    $destPath = Join-Path $InstallDir "memwallet.exe"
    Copy-Item -Path $exeSource -Destination $destPath -Force
    Write-Output "memwallet instalado en $destPath (SHA-256 verificado)"
}
catch {
    Write-Error "memwallet install: $($_.Exception.Message)"
    exit 1
}
finally {
    if (Test-Path $tmpDir) {
        Remove-Item -Path $tmpDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
