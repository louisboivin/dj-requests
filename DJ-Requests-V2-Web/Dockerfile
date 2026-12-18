FROM golang:1.24-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -o /djrequests .
FROM alpine:3.22
RUN adduser -D dj && mkdir /app && chown dj /app
WORKDIR /app
COPY --from=build /djrequests /usr/local/bin/djrequests
USER dj
EXPOSE 8080
CMD ["djrequests"]
