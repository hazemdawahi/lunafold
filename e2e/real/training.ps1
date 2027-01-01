# training.sh for a Windows PC: the same lines in the same files, with what every Windows has (Windows PowerShell 5.1).
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File training.ps1 180
param([int]$Minutes = 180, [double]$Every = 3)
$ErrorActionPreference = 'Stop'
$steps = $Minutes * 20

function At([string]$name) { Join-Path $PSScriptRoot $name }
# With a line feed alone, as the other script writes it.
function Add([string]$name, [string]$line) { [IO.File]::AppendAllText((At $name), "$line`n") }
function Step([string]$what) {
  $line = "$([DateTimeOffset]::UtcNow.ToUnixTimeSeconds()) $what $PID"
  Add 'log.txt' $line
  [Console]::Out.WriteLine($line)
}
function Checksum([string]$name) {
  $sha = [Security.Cryptography.SHA256]::Create()
  $file = [IO.File]::OpenRead((At $name))
  try { [BitConverter]::ToString($sha.ComputeHash($file)).Replace('-', '').ToLowerInvariant() } finally { $file.Dispose() }
}

if (Test-Path (At 'input.bin')) { Add 'read.txt' (Checksum 'input.bin') }
$card = Get-Command nvidia-smi -ErrorAction SilentlyContinue
for ($step = 1; $step -le $steps; $step++) {
  Step $step
  if ($card -and $step % 20 -eq 0) {
    Add 'card.txt' (& $card.Source --query-gpu=name,utilization.gpu,memory.used --format=csv,noheader | Select-Object -First 1)
  }
  if ($step % 200 -eq 0) {
    $name = "checkpoint-$($step / 200).bin"
    $bytes = New-Object byte[] 8388608
    (New-Object Random).NextBytes($bytes)
    [IO.File]::WriteAllBytes((At "$name.part"), $bytes)
    $sum = Checksum "$name.part"
    [IO.File]::Move((At "$name.part"), (At $name))
    Add 'checksums.txt' "$sum $name"
  }
  Start-Sleep -Milliseconds ([int]($Every * 1000))
}
Step 'end'
