FROM node:22-alpine AS web
WORKDIR /web
COPY --from=website /package*.json ./
RUN npm ci --no-fund --no-audit
COPY --from=website /index.html /tsconfig.json /vite.config.ts ./
COPY --from=website /src/ ./src/
RUN npm run build

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.* ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY ui/ ./ui/
COPY --from=web /web/dist ./ui/dist
RUN CGO_ENABLED=0 go build -trimpath -tags embed_ui -o /error-hub ./cmd/error-hub

FROM alpine:3.23
RUN adduser -D -u 10001 hub && mkdir /data && chown hub /data && chmod 700 /data
COPY --from=build /error-hub /usr/local/bin/error-hub
USER hub
ENV ADDR=:8188 DATA_DIR=/data
EXPOSE 8188
ENTRYPOINT ["/usr/local/bin/error-hub"]
