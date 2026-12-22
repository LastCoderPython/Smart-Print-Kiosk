#!/bin/bash
# T-BENCH: verifies the printer for the kiosk's money-safety model.
#   1. Driverless IPP support  (IPP Everywhere / "everywhere" queue model)
#   2. Held-job submit + release (the payment-gated print mechanic)
#   3. job-media-sheets-completed (mechanical page truth for jam refunds)
# Expects: PRINTER_IP env, /test.pdf mounted.
set -u
IP="${PRINTER_IP:-169.254.217.99}"
URI="ipp://${IP}/ipp/print"

export DEBIAN_FRONTEND=noninteractive
apt-get update -qq >/dev/null
apt-get install -y -qq cups cups-client cups-ipp-utils >/dev/null 2>&1

echo "════ 1. IPP attributes (driverless verdict) ════"
ipptool -tv "$URI" get-printer-attributes.test 2>&1 |
	grep -E '(printer-state |ipp-versions|document-format-supported|printer-name|sides-supported|printer-make-and-model)' |
	head -15

echo ""
echo "════ 2. Driverless queue + held job + release ════"
cupsd 2>/dev/null || (cupsd -f &) 
sleep 2

if lpadmin -p demo -E -v "$URI" -m everywhere; then
	echo "QUEUE_OK: lpadmin everywhere succeeded (printer supplies full IPP attributes)"
else
	echo "QUEUE_FAIL: driverless queue creation failed — D5 NEGATIVE"
	exit 1
fi

OUT=$(lp -d demo -o job-hold-until=indefinite /test.pdf 2>&1)
echo "submit: $OUT"
JOB=$(echo "$OUT" | grep -o 'demo-[0-9]*' | head -1)
echo "held job: $JOB"

echo "-- job while held:"
lpstat -W not-completed -o demo || true

echo "-- releasing (paper should feed NOW)…"
lp -i "$JOB" -H resume
sleep 15

if lpstat -W completed -o demo | grep -q .; then
	echo "PRINT_COMPLETED: paper out, CUPS saw completion"
else
	echo "NOT_COMPLETED after 15s — checking once more…"
	sleep 10
	lpstat -W completed -o demo | grep -q . && echo "PRINT_COMPLETED (slow)" || echo "PRINT_FAIL"
fi

echo ""
echo "════ 3. job-media-sheets-completed (refund evidence) ════"
cat >/tmp/gj.test <<'EOF'
{
  OPERATION Get-Jobs
  GROUP operation-attributes-tag
  ATTR charset attributes-charset utf-8
  ATTR language attributes-natural-language en
  ATTR uri printer-uri $uri
  ATTR keyword which-jobs completed
  ATTR keyword requested-attributes job-id,job-state,job-media-sheets-completed,job-name
}
EOF
ipptool -tv "$URI" /tmp/gj.test 2>&1 |
	grep -Ei '(job-id |job-state |job-media-sheets-completed|job-name )' |
	head -12

echo ""
echo "════ T-BENCH summary ════"
echo "driverless-queue: check QUEUE_OK above"
echo "print-release: check PRINT_COMPLETED above"
echo "sheets: check job-media-sheets-completed above (want: 2)"
