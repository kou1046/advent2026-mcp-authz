# adapter / aggregator / mcp の3つを、1つの Dockerfile で建てる。
# どれを建てるかは --build-arg CMD=<adapter|aggregator|mcp> で切り替える。
# マルチステージで、最終段は distroless/static（非 root、シェル無し、バイナリのみ）。
FROM golang:1.26.5 AS build
ARG CMD
WORKDIR /src

# 依存は先に取る（レイヤーキャッシュを効かせる）。
COPY go.mod go.sum ./
RUN go mod download

COPY api ./api
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -o /app ./cmd/${CMD}

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /app /app
ENTRYPOINT ["/app"]
