FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
COPY web/ ./web/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /rolloutlab .
FROM alpine:3.22
RUN adduser -D -u 10001 app
COPY --from=build /rolloutlab /usr/local/bin/rolloutlab
USER app
ENV HOST=0.0.0.0 PORT=8080
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/rolloutlab"]
