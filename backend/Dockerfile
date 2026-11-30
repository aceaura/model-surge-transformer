FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/server ./cmd/server

FROM alpine:3.21
# ca-certificates 供管理面 HTTPS 出站（如有）校验证书，tzdata 让日志时间戳可读。
RUN apk add --no-cache ca-certificates tzdata && adduser -D -u 10001 mst
COPY --from=build /out/server /usr/local/bin/server
USER mst
EXPOSE 12348
ENTRYPOINT ["/usr/local/bin/server"]