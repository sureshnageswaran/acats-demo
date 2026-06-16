echo "Waiting for XTDB to be ready..."
for i in {1..60}; do
  if curl -sf http://localhost:8080/healthz/started > /dev/null 2>&1; then
    echo "XTDB is ready."
    break
  fi
  if [ $i -eq 60 ]; then
    echo "XTDB did not become ready within 60 seconds. Aborting." >&2
    exit 1
  fi
  sleep 1
done
