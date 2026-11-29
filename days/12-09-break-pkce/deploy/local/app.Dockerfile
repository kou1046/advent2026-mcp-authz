FROM golang:1.26.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
# どのコマンド（mcp / client / attacker）をビルドするかを、ビルド時に渡す。
ARG CMD
RUN CGO_ENABLED=0 go build -trimpath -o /app ./cmd/${CMD}

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /app /app
ENTRYPOINT ["/app"]
