param(
    [switch]$Check,
    [string]$Compiler = '',
    [string]$Plugin = ''
)

$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path -Parent $PSScriptRoot
$protocolSource = Join-Path $repoRoot 'proto'
$protocolOutput = Join-Path $repoRoot 'pb'

if (-not $Compiler) {
    $Compiler = (Get-Command protoc -ErrorAction Stop).Source
}
if (-not $Plugin) {
    $Plugin = (Get-Command protoc-gen-go -ErrorAction Stop).Source
}

$protocolTarget = $protocolOutput
$tempDir = ''
if ($Check) {
    $tempDir = Join-Path ([System.IO.Path]::GetTempPath()) ('agf_proto_check_' + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tempDir | Out-Null
    $protocolTarget = $tempDir
}

try {
    $protocolInputs = @(Get-ChildItem -LiteralPath $protocolSource -Filter '*.proto' -File | Sort-Object Name | ForEach-Object FullName)
    & $Compiler "--proto_path=$protocolSource" "--plugin=protoc-gen-go=$Plugin" "--go_out=$protocolTarget" --go_opt=paths=source_relative $protocolInputs
    if ($LASTEXITCODE -ne 0) {
        throw "protoc failed with exit code $LASTEXITCODE"
    }
    if ($Check) {
        $protocolChanged = @()
        foreach ($protocolGenerated in Get-ChildItem -LiteralPath $protocolTarget -File -Filter '*.pb.go') {
            $protocolExisting = Join-Path $protocolOutput $protocolGenerated.Name
            if (-not (Test-Path -LiteralPath $protocolExisting) -or
                (Get-FileHash -LiteralPath $protocolGenerated.FullName).Hash -ne (Get-FileHash -LiteralPath $protocolExisting).Hash) {
                $protocolChanged += $protocolGenerated.Name
            }
        }
        if ($protocolChanged.Count) {
            throw ('Generated files differ: ' + ($protocolChanged -join ', '))
        }
        Write-Output ('Generated protocol files match all ' + $protocolInputs.Count + ' source files.')
    } else {
        Write-Output ('Generated pb/*.pb.go from ' + $protocolInputs.Count + ' proto files.')
    }
} finally {
    if ($tempDir -and (Test-Path -LiteralPath $tempDir)) {
        Remove-Item -LiteralPath $tempDir -Recurse -Force
    }
}
