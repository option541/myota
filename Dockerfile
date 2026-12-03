FROM golang:1.22-alpine AS builder
ENV GOPROXY=https://goproxy.cn,direct
ENV GOSUMDB=off
WORKDIR /src
COPY go.mod .
COPY *.go ./
RUN go mod tidy && CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /app .

FROM alpine:3.19
RUN apk add --no-cache ca-certificates tzdata
COPY --from=builder /app /usr/local/bin/myota-server
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/myota-server"]
