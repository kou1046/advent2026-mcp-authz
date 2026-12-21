# どのサービスも同じ Go モジュール。CMD（cmd 以下のどれを建てるか）だけ build-arg で変える。
# 外部依存は無い（標準ライブラリだけ）ので go.sum も go mod download も要らない。
FROM golang:1.26.5-alpine AS build
ARG CMD
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -o /app ./cmd/${CMD}

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /app /app
ENTRYPOINT ["/app"]
