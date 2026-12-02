# SPDX-License-Identifier: GPL-3.0-or-later
# Windows PowerShell 5.1. One file, one route, no service or firewall changes.
[CmdletBinding()]
param(
    [Parameter(Mandatory=$true)][string]$Movie,
    [Parameter(Mandatory=$true)][string]$Bind,
    [ValidateRange(1024,65535)][int]$Port = 8086,
    [string]$Client
)
$ErrorActionPreference = 'Stop'

function Test-PrivateV4([string]$Address) {
    if ($Address -cnotmatch '^((0|[1-9][0-9]{0,2})\.){3}(0|[1-9][0-9]{0,2})$') { return $false }
    $b = $Address.Split('.')
    foreach ($n in $b) { if ([int]$n -gt 255) { return $false } }
    $a = [int]$b[0]; $c = [int]$b[1]
    return ($a -eq 10 -or ($a -eq 172 -and $c -ge 16 -and $c -le 31) -or
                         ($a -eq 192 -and $c -eq 168))
}

function Send-Header($Stream, [string]$Status, [long]$Bytes) {
    $wire = [Text.Encoding]::ASCII.GetBytes(
        "HTTP/1.0 $Status`r`nContent-Type: application/octet-stream`r`nContent-Length: $Bytes`r`nConnection: close`r`n`r`n")
    $Stream.Write($wire, 0, $wire.Length)
}

function Read-RequestLine($Stream) {
    # One header only. Bound both the byte count and time, even for a trickle.
    $watch = [Diagnostics.Stopwatch]::StartNew()
    $buf = New-Object byte[] 4096
    $used = 0
    while ($used -lt $buf.Length) {
        $left = 5000 - [int]$watch.ElapsedMilliseconds
        if ($left -le 0) { return $null }
        $Stream.ReadTimeout = $left
        $n = $Stream.Read($buf, $used, $buf.Length - $used)
        if ($n -eq 0) { return $null }
        $used += $n
        $head = [Text.Encoding]::ASCII.GetString($buf, 0, $used)
        if ($head.IndexOf("`r`n`r`n", [StringComparison]::Ordinal) -ge 0) {
            return $head.Substring(0, $head.IndexOf("`r`n", [StringComparison]::Ordinal))
        }
    }
    return $null
}

if (!(Test-PrivateV4 $Bind) -or ($Client -and !(Test-PrivateV4 $Client))) {
    throw 'Use a private dotted IPv4 address for -Bind (and, optionally, -Client).'
}
$item = Get-Item -LiteralPath $Movie
if ($item -isnot [IO.FileInfo] -or $item.Extension -ine '.r16' -or
    ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
    throw 'Choose a regular .R16 file, not a directory or link.'
}

$file = $null
$listener = $null
try {
    # Hold just the one selected file open. Read sharing denies modification.
    $file = [IO.File]::Open($item.FullName, [IO.FileMode]::Open,
                            [IO.FileAccess]::Read, [IO.FileShare]::Read)
    if (!$file.Length) { throw 'The selected movie is empty.' }
    $length = $file.Length
    $buffer = New-Object byte[] 16384
    $listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Parse($Bind), $Port)
    $listener.Server.ExclusiveAddressUse = $true
    $listener.Start(4)
    Write-Host "Trusted LAN only. Ctrl+C to stop. ELKS command:"
    Write-Host "  urlget http://${Bind}:${Port}/MOVIE.R16 > MOVIE.R16"
    while ($true) {
        # Poll briefly so Windows PowerShell can service Ctrl+C while idle.
        if (!$listener.Pending()) { Start-Sleep -Milliseconds 100; continue }
        $peer = $listener.AcceptTcpClient()
        try {
            $socketAddress = $peer.Client.RemoteEndPoint.Address.ToString()
            $stream = $peer.GetStream()
            $stream.WriteTimeout = 30000
            $request = Read-RequestLine $stream
            if (!(Test-PrivateV4 $socketAddress) -or ($Client -and $socketAddress -ne $Client)) {
                Send-Header $stream '403 Forbidden' 0
                continue
            }
            if ($request -cnotmatch '^([A-Z]+) ([^\x00-\x20\x7f]+) HTTP/1\.[01]$') {
                Send-Header $stream '400 Bad Request' 0
                continue
            }
            $method = $Matches[1]; $route = $Matches[2]
            if ($method -cne 'GET' -and $method -cne 'HEAD') {
                Send-Header $stream '405 Method Not Allowed' 0
                continue
            }
            if ($route -cne '/MOVIE.R16') {
                Send-Header $stream '404 Not Found' 0
                continue
            }
            Send-Header $stream '200 OK' $length
            if ($method -ceq 'HEAD') { continue }
            $file.Position = 0
            $left = $length
            while ($left -gt 0) {
                $n = $file.Read($buffer, 0, [int][Math]::Min([long]$buffer.Length, $left))
                if (!$n) { throw 'The selected file was truncated.' }
                $stream.Write($buffer, 0, $n)
                $left -= $n
            }
        } catch [System.IO.IOException] {
            # Disconnect or deadline: close this client, allow a clean retry.
        } finally {
            $peer.Close()
        }
    }
} finally {
    if ($listener) { $listener.Stop() }
    if ($file) { $file.Dispose() }
}
