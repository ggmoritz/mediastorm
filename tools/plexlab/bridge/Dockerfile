# mediastorm built from a worktree, to run the flows against its bridges.
FROM golang:1.26.12-bookworm
RUN apt-get update && apt-get install -y --no-install-recommends ffmpeg python3 && rm -rf /var/lib/apt/lists/*
COPY run.sh /run.sh
CMD ["sh", "/run.sh"]
