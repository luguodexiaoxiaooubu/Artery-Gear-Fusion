param(
    [Parameter(Mandatory = $true)]
    [string]$ServerExe,
    [Parameter(Mandatory = $true)]
    [string]$Ports
)

$ErrorActionPreference = 'SilentlyContinue'
$portList = @()
foreach ($raw in ($Ports -split ',')) {
    $n = 0
    if ([int]::TryParse($raw.Trim(), [ref]$n) -and $n -ge 1 -and $n -le 65535) {
        if ($portList -notcontains $n) { $portList += $n }
    }
}
if ($portList.Count -eq 0) { exit 0 }

$targetExeFull = ''
try { $targetExeFull = [System.IO.Path]::GetFullPath($ServerExe) } catch { $targetExeFull = $ServerExe }
$targetDir = ''
try { $targetDir = [System.IO.Path]::GetDirectoryName($targetExeFull) } catch {}

function Get-ListeningPortOwners([int[]]$checkPorts) {
    $map = @{}
    $conns = $null
    if (Get-Command Get-NetTCPConnection -ErrorAction SilentlyContinue) {
        $conns = Get-NetTCPConnection -State Listen -ErrorAction SilentlyContinue | Where-Object { $checkPorts -contains [int]$_.LocalPort }
        foreach ($c in $conns) {
            $p = [int]$c.LocalPort
            $pidVal = [int]$c.OwningProcess
            if ($pidVal -gt 0 -and -not $map.ContainsKey($pidVal)) {
                $map[$pidVal] = $p
            }
        }
    } else {
        $lines = netstat -ano -p TCP 2>$null
        foreach ($ln in $lines) {
            if ($ln -match '^\s*TCP\s+\S+:(\d+)\s+\S+\s+LISTENING\s+(\d+)\s*$') {
                $p = [int]$Matches[1]
                $pidVal = [int]$Matches[2]
                if (($checkPorts -contains $p) -and $pidVal -gt 0 -and -not $map.ContainsKey($pidVal)) {
                    $map[$pidVal] = $p
                }
            }
        }
    }
    return $map
}

$owners = Get-ListeningPortOwners $portList
if ($owners.Count -eq 0) { exit 0 }

$killedAny = $false
foreach ($kv in $owners.GetEnumerator()) {
    $pidVal = [int]$kv.Key
    $portVal = [int]$kv.Value
    $proc = Get-Process -Id $pidVal -ErrorAction SilentlyContinue
    $cim = Get-CimInstance Win32_Process -Filter "ProcessId=$pidVal" -ErrorAction SilentlyContinue
    $procName = if ($proc) { $proc.ProcessName } elseif ($cim) { [System.IO.Path]::GetFileNameWithoutExtension($cim.Name) } else { 'unknown' }
    $exePath = if ($cim -and $cim.ExecutablePath) { $cim.ExecutablePath } elseif ($proc) { $proc.Path } else { '' }

    $isOurServer = $false
    if ($procName -ieq 'server') {
        if (-not $exePath -or ($exePath -ieq $targetExeFull)) {
            $isOurServer = $true
        } elseif ($targetDir -and ($exePath -like "$targetDir*")) {
            $isOurServer = $true
        } else {
            $otherDir = Split-Path $exePath -Parent
            if ($otherDir -and (Test-Path (Join-Path $otherDir 'data\config\BattleData_Xls.json'))) {
                $isOurServer = $true
            }
        }
    }

    if (-not $isOurServer) {
        $detail = if ($exePath) { "$procName ($exePath)" } else { $procName }
        Write-Host "[错误] 端口 $portVal 已被其他程序占用: $detail (PID=$pidVal)" -ForegroundColor Red
        Write-Host "       为防止误杀，请先手动关闭该程序，或修改 server.env 中的端口后再启动。" -ForegroundColor Yellow
        exit 2
    }

    Write-Host "[清理] 检测到残留的旧服务端进程 server.exe (PID=$pidVal, 占用端口 $portVal)，正在优雅关闭并保存存档..." -ForegroundColor Yellow
    $killedAny = $true
    if ($proc) {
        [void]$proc.CloseMainWindow()
    }
    & taskkill /PID $pidVal >$null 2>&1

    $exited = $false
    for ($i = 0; $i -lt 25; $i++) {
        Start-Sleep -Milliseconds 200
        if (-not (Get-Process -Id $pidVal -ErrorAction SilentlyContinue)) {
            $exited = $true
            break
        }
    }
    if (-not $exited) {
        Write-Host "[清理] 旧服务端 PID=$pidVal 未在 5 秒内退出，执行强制结束..." -ForegroundColor DarkYellow
        & taskkill /F /PID $pidVal >$null 2>&1
        Start-Sleep -Milliseconds 400
    }
}

if ($killedAny) {
    Start-Sleep -Milliseconds 300
    $remain = Get-ListeningPortOwners $portList
    if ($remain.Count -gt 0) {
        foreach ($kv in $remain.GetEnumerator()) {
            Write-Host "[错误] 清理后端口 $($kv.Value) 仍被 PID=$($kv.Key) 占用，请手动检查任务管理器。" -ForegroundColor Red
        }
        exit 3
    }
    Write-Host "[清理] 旧服务端已安全退出，端口已释放。" -ForegroundColor Green
}
exit 0
