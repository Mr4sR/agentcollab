# syntax=docker/dockerfile:1.7
# ---------------------------------------------------------------------------
# AgentCollab production image.
#
# The dashboard is built from source inside this file and handed to the Go
# build through a named build stage, so the image never depends on a committed
# frontend/dist (which is gitignored) or on the Docker build context containing
# it. That makes the image reproducible from a clean clone.
# ---------------------------------------------------------------------------

ARG GO_BUILDER_IMAGE=golang:1.26-alpine
ARG NODE_BUILDER_IMAGE=node:22-alpine
ARG RUNTIME_IMAGE=alpine:3.21

FROM ${NODE_BUILDER_IMAGE} AS frontend
WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json* ./
RUN npm ci --no-audit --no-fund
COPY frontend/ ./
RUN npm run build

FROM ${GO_BUILDER_IMAGE} AS backend
WORKDIR /src
RUN apk add --no-cache git ca-certificates
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
# The runtime resolves its dashboard at AC_FRONTEND_DIR, so the Go stage does
# not need the build output; it is copied straight into the runtime image.
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/agentcollab ./cmd/server

FROM ${RUNTIME_IMAGE} AS runtime
RUN apk add --no-cache ca-certificates tzdata curl && \
    addgroup -S -g 10001 agentcollab && \
    adduser -S -u 10001 -G agentcollab -h /app agentcollab
WORKDIR /app
COPY --from=backend /out/agentcollab /usr/local/bin/agentcollab
COPY --from=frontend /src/frontend/dist /app/frontend/dist
RUN mkdir -p /app/data && chown -R agentcollab:agentcollab /app
USER agentcollab
ENV AC_DATA_DIR=/app/data \
    AC_FRONTEND_DIR=/app/frontend/dist \
    AC_HTTP_ADDR=:8080
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=5s --start-period=20s --retries=5 \
    CMD curl -fsS http://127.0.0.1:8080/api/v1/health || exit 1
ENTRYPOINT ["/usr/local/bin/agentcollab"]
CMD ["serve"]