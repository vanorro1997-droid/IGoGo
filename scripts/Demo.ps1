# Works with Windows PowerShell 5.1 and PowerShell 7.
param(
    [int]$Port = 8081,
    [ValidateSet('train','bus')][string]$Transport = 'train',
    [switch]$Preview
)
$ErrorActionPreference = 'Stop'
$base = "http://127.0.0.1:$Port"
$headers = @{}
function Invoke-IGoGoDemoPost([string]$Path, $Payload) {
    Invoke-RestMethod -Uri "$base$Path" -Method Post -Headers $headers -ContentType 'application/json' -Body ($Payload | ConvertTo-Json -Depth 6) -TimeoutSec 25
}

if (-not $Preview) {
    $session = Invoke-IGoGoDemoPost '/api/auth/register' @{
        email = "demo-$([guid]::NewGuid())@example.test"
        password = [guid]::NewGuid().ToString('N')
    }
    $headers.Authorization = "Bearer $($session.token)"
}
$request = @{
    from = @{lat = 55.756; lon = 37.618}
    to = @{lat = 55.802; lon = 37.524}
    earliest_departure = [DateTime]::UtcNow.AddSeconds(12).ToString('yyyy-MM-ddTHH:mm:ssZ')
    timezone = 'Europe/Moscow'
    transport = $Transport
    boarding_buffer_sec = 300
}
$minutes = 60
if ($Transport -eq 'bus') {
    $request.from = @{lat = 55.701; lon = 37.601}
    $request.to = @{lat = 55.751; lon = 37.701}
    $minutes = 30
}
$plan = Invoke-IGoGoDemoPost '/trips/plan' $request
if ($Preview) {
    $plan | ConvertTo-Json -Depth 12
    return
}
$selected = Invoke-IGoGoDemoPost '/trips' @{plan_id = $plan.plan_id; option_id = $plan.options[0].option_id}
$trip = Invoke-RestMethod -Uri "$base/trips/$($selected.id)" -Headers $headers -TimeoutSec 10
if ($trip.id -ne $selected.id -or $trip.segments.Count -ne 3) {throw 'Trip did not round-trip'}
$events = Invoke-IGoGoDemoPost "/trips/$($trip.id)/reminders" @{prepare_minutes = $minutes}
[ordered]@{trip = $trip; reminders = $events.reminders} | ConvertTo-Json -Depth 12
Invoke-RestMethod -Uri "$base/api/auth/logout" -Method Post -Headers $headers -TimeoutSec 10 | Out-Null
