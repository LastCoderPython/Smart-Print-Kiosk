@echo off
REM Double-click "pay now" trigger for the demo kiosk.
REM Fires the signed synthetic Razorpay webhook at the LIVE cloud for the job
REM currently AWAITING_PAYMENT on http://localhost:8081.
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0pay.ps1"
echo.
pause
