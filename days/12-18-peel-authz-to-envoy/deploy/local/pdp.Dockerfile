FROM golang:1.26.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -o /pdp ./cmd/pdp

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /pdp /pdp
# 判断は OpenFGA に委ねるので、焼き込むポリシーファイルは無い（FGA_API で OpenFGA を指す）。
WORKDIR /
ENTRYPOINT ["/pdp"]
