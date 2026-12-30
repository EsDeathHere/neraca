# syntax=docker/dockerfile:1
FROM node:22-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

FROM golang:1.27-alpine AS api
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /neraca ./cmd/neraca

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=api /neraca /neraca
COPY --from=web /web/dist /web
ENV NERACA_WEB_DIR=/web PORT=8080
EXPOSE 8080
USER nonroot
ENTRYPOINT ["/neraca"]
