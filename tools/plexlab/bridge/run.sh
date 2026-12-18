# Build the mounted source and run it; restart the container after a change.
set -e
cd /src
go build -o /tmp/mediastorm .
cd /data-dir
exec /tmp/mediastorm
