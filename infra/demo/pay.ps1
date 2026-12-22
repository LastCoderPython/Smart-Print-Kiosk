# Demo "pay now" — fires a correctly signed webhook at the LIVE cloud for
# whichever job is AWAITING_PAYMENT on the local demo kiosk.
#
# Usage (from any terminal):
#   powershell -ExecutionPolicy Bypass -File D:\PRINT-KIOSK\infra\demo\pay.ps1
#
# Reads the webhook secret from the local demo kit (.demo-certs\prod.env);
# no secrets are stored in this file.
$state = Invoke-RestMethod http://localhost:8081/api/state
$job = $state.active_jobs.PSObject.Properties |
	Where-Object { $_.Value.state -eq 'AWAITING_PAYMENT' } |
	Select-Object -First 1

if (-not $job) {
	Write-Host "No job is awaiting payment. Current state:"
	$state | ConvertTo-Json -Depth 5
	exit
}

$jobId = $job.Name
$amount = $job.Value.amount_paise
Write-Host "Paying job $jobId ($amount paise)..."

$secret = (Select-String -Path D:\PRINT-KIOSK\.demo-certs\prod.env -Pattern '^RAZORPAY_WEBHOOK_SECRET=(.+)$').Matches[0].Groups[1].Value.Trim()
$payId = "pay_" + [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
$body = '{"event":"qr_code.credited","payload":{"payment":{"entity":{"id":"' + $payId + '","amount":' + $amount + ',"status":"captured","notes":{"kiosk_id":"K001","job_id":"' + $jobId + '"}}}}}'

$hmac = [System.Security.Cryptography.HMACSHA256]::new([Text.Encoding]::UTF8.GetBytes($secret))
$sig = ($hmac.ComputeHash([Text.Encoding]::UTF8.GetBytes($body)) | ForEach-Object { $_.ToString('x2') }) -join ''

$r = Invoke-WebRequest -Uri https://printkiosk.duckdns.org/webhooks/razorpay -Method Post -ContentType 'application/json' -Headers @{ 'X-Razorpay-Signature' = $sig; 'X-Razorpay-Event-Id' = ('ev_' + $payId) } -Body $body -UseBasicParsing
Write-Host "Webhook accepted: HTTP $($r.StatusCode)"

# Follow the job to completion (the kiosk screen shows the same walk)
$deadline = (Get-Date).AddSeconds(60)
while ((Get-Date) -lt $deadline) {
	Start-Sleep -Seconds 2
	$s = Invoke-RestMethod http://localhost:8081/api/state
	$j = $s.active_jobs.$jobId
	if ($j -and $j.state -in 'COMPLETED', 'FAILED') {
		Write-Host "Job $jobId -> $($j.state) (sheets: $($j.sheets_done))"
		exit
	}
}
Write-Host "Job $jobId still running after 60s - check the kiosk screen."
