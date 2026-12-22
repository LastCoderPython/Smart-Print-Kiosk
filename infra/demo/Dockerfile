# Demo edge: the CI-built edge image + CUPS client stack, wired to a real
# printer over the network. Runs on the demo host (laptop), talks to the
# LIVE production cloud.
#
#   docker build -t kiosk-edge:demo -f infra/demo/Dockerfile .
#   (builds FROM the locally built kiosk-edge:dev image)
FROM kiosk-edge:dev

# CUPS daemon + lp/lpstat/cancel/lpadmin + cups-filters (PDF→raster filter
# chain — REQUIRED for everywhere queues to accept application/pdf; Debian
# installs this automatically, Alpine splits it out) + poppler (pdfinfo
# already in base)
RUN apk add --no-cache cups cups-client cups-filters ipptool

COPY entrypoint.sh /demo-entrypoint.sh
RUN chmod +x /demo-entrypoint.sh

ENTRYPOINT ["/demo-entrypoint.sh"]
