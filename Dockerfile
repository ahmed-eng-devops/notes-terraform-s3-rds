FROM golang:1.25-alpine AS builder
WORKDIR /app
COPY go.mod ./
COPY main.go ./
RUN go mod tidy
RUN CGO_ENABLED=0 GOOS=linux go build -o notes-app .

FROM alpine:3.19
WORKDIR /app
COPY --from=builder /app/notes-app .
EXPOSE 8000
CMD ["./notes-app"]